package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"csgclaw/internal/agentengine/contract"
)

type attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	MIME string `json:"mime_type"`
	Size int64  `json:"size_bytes"`
	SHA  string `json:"sha256"`
}

type attachmentTransport struct {
	base     *url.URL
	token    func() (string, error)
	instance string
	client   *http.Client
}

func newAttachmentTransport(endpoint string, token func() (string, error), instance string) *attachmentTransport {
	address, _ := url.Parse(endpoint)
	if address.Scheme == "wss" {
		address.Scheme = "https"
	} else {
		address.Scheme = "http"
	}
	address.Path = strings.TrimSuffix(address.Path, "/v1/worker/connect")
	address.RawQuery = ""
	return &attachmentTransport{base: address, token: token, instance: instance, client: &http.Client{
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *attachmentTransport) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	token, err := c.token()
	if err != nil {
		return nil, err
	}
	address := *c.base
	address.Path += path
	req, err := http.NewRequestWithContext(ctx, method, address.String(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Worker-Instance", c.instance)
	return req, nil
}

func (c *attachmentTransport) input(ctx context.Context, run, id string, files contract.FileInterface) (contract.InputPart, error) {
	var part contract.InputPart
	if !safeID.MatchString(id) {
		return part, errors.New("invalid attachment ID")
	}
	req, err := c.request(ctx, http.MethodGet, "/v1/worker/runs/"+run+"/inputs/"+id, nil)
	if err != nil {
		return part, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return part, err
	}
	defer resp.Body.Close()
	_, disp, parseErr := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	if resp.StatusCode != 200 || parseErr != nil || disp["filename"] == "" || resp.ContentLength < 0 || resp.ContentLength > 64<<20 || resp.Header.Get("X-Attachment-SHA256") == "" {
		return part, errors.New("attachment could not be retrieved")
	}
	file, err := files.Create(ctx, contract.FileCreateRequest{Name: disp["filename"], MIMEType: resp.Header.Get("Content-Type"), SizeBytes: resp.ContentLength, SHA256: resp.Header.Get("X-Attachment-SHA256")}, resp.Body)
	if err != nil {
		return part, err
	}
	return contract.InputPart{Kind: contract.InputPartFile, File: &contract.InputFile{ID: file.ID, AttachmentID: id}}, nil
}

func (c *attachmentTransport) output(ctx context.Context, run string, file contract.FileContent) (attachment, error) {
	defer file.Content.Close()
	path := "/v1/worker/runs/" + run + "/outputs"
	req, err := c.request(ctx, http.MethodPost, path, file.Content)
	if err != nil {
		return attachment{}, err
	}
	req.ContentLength = file.Metadata.SizeBytes
	if req.ContentLength == 0 {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", file.Metadata.MediaType)
	req.Header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Metadata.Name}))
	resp, err := c.client.Do(req)
	if err != nil {
		return attachment{}, err
	}
	defer resp.Body.Close()
	var out attachment
	if resp.StatusCode != 201 || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out) != nil || out.SHA != file.Metadata.SHA256 {
		return attachment{}, errors.New("attachment could not be published")
	}
	return out, nil
}
