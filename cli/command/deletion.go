package command

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"

	"csgclaw/internal/activity"
	"csgclaw/internal/apiclient"
)

type DeletionConfirmation struct {
	target, activity, locale *string
	request                  *bool
}

func AddDeletionConfirmation(fs *flag.FlagSet) DeletionConfirmation {
	return DeletionConfirmation{
		request:  fs.Bool("request-confirmation", false, "ask for typed confirmation in the Manager chat"),
		locale:   fs.String("confirmation-locale", "en", "confirmation prompt language (en or zh)"),
		target:   fs.String("confirm", "", "repeat the exact target ID to confirm terminal deletion"),
		activity: fs.String("confirmation-id", "", "confirmed chat interaction ID (Manager only)"),
	}
}

func (c DeletionConfirmation) Requested() bool {
	return *c.request
}

func (c DeletionConfirmation) Request(w io.Writer, kind, id, name string) error {
	if os.Getenv("CSGCLAW_CALLER_AGENT_ID") == "" {
		return fmt.Errorf("--request-confirmation requires a Manager chat")
	}
	if *c.target != "" || *c.activity != "" {
		return fmt.Errorf("--request-confirmation cannot be combined with a confirmation flag")
	}
	header := "Confirm deletion"
	question := fmt.Sprintf("Delete %s (%s)? This permanently removes the resource. Type exactly: Confirm deletion %s", name, id, id)
	switch *c.locale {
	case "zh":
		header = "删除确认"
		question = fmt.Sprintf("永久删除 %s（%s）？请输入完整确认语：确认删除 %s", name, id, id)
	case "en":
	default:
		return fmt.Errorf("--confirmation-locale must be en or zh")
	}
	if kind == "publication" {
		header = "Confirm unpublish"
		question = fmt.Sprintf("Withdraw the public listing for %s (%s)? Your local agent is kept. Type exactly: Confirm unpublish %s", name, id, id)
		if *c.locale == "zh" {
			header = "撤下公开发布"
			question = fmt.Sprintf("撤下 %s（%s）的公开发布？本机智能体会保留。请输入完整确认语：确认撤下 %s", name, id, id)
		}
	}
	payload, err := json.Marshal(activity.RequestUserInputArgs{
		Questions: []activity.RequestUserInputQuestion{{
			ID: "delete-" + kind + ":" + id, Header: header, Question: question, IsOther: true,
			Options: []activity.RequestUserInputOption{},
		}},
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "::csgclaw-output::request_user_input %s\n", payload)
	return err
}

func (c DeletionConfirmation) Delete(ctx context.Context, client *apiclient.Client, path, id string) error {
	return c.DeleteJSON(ctx, client, path, id, nil)
}

func (c DeletionConfirmation) DeleteJSON(ctx context.Context, client *apiclient.Client, path, id string, result any) error {
	if os.Getenv("CSGCLAW_CALLER_AGENT_ID") != "" {
		if *c.target != "" {
			return fmt.Errorf("chat deletion requires a confirmed interaction")
		}
	} else if *c.target != id {
		return fmt.Errorf("confirm deletion by passing --confirm with the exact target ID (%s)", id)
	}
	return client.WithDeletionConfirmation(*c.activity).DoJSON(ctx, http.MethodDelete, path, nil, result)
}
