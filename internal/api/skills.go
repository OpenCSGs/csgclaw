package api

import (
	"archive/zip"
	"compress/flate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/skill/discovery"
	skilllocal "csgclaw/internal/skill/local"
	skillsystem "csgclaw/internal/skill/system"
	"csgclaw/internal/utils/filebrowse"
)

func (h *Handler) handleSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	root, err := skilllocal.SkillsRoot()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	items, err := listSkills(root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) handleSkillUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	root, err := skilllocal.SkillsRoot()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if appRequestAgentID(r) != "" {
		r.Body = http.MaxBytesReader(w, r.Body, 33<<20)
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "skill zip file is required", http.StatusBadRequest)
		return
	}
	defer file.Close()

	archive, err := io.ReadAll(file)
	if err != nil {
		http.Error(w, "read skill zip file failed", http.StatusBadRequest)
		return
	}
	item, err := skilllocal.InstallArchive(root, header.Filename, archive)
	if err != nil {
		var duplicate *skilllocal.SkillAlreadyExistsError
		var corruptZip flate.CorruptInputError
		switch {
		case errors.As(err, &duplicate):
			writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{
				"code":       "skill_already_exists",
				"message":    fmt.Sprintf("A skill named %q already exists. Do not import it again.", duplicate.Name),
				"skill_name": duplicate.Name,
			}})
		case errors.Is(err, skilllocal.ErrSkillAlreadyExists):
			writeCodedAPIError(w, http.StatusConflict, "skill_already_exists", "A skill with this name already exists. Do not import it again.")
		case errors.Is(err, skilllocal.ErrSkillArchiveTooLarge):
			writeCodedAPIError(w, http.StatusRequestEntityTooLarge, "skill_archive_too_large", "The ZIP file and its extracted contents must each be at most 64 MiB.")
		case errors.Is(err, skilllocal.ErrSkillArchiveEmpty),
			errors.Is(err, skilllocal.ErrSkillArchiveUnsafe),
			errors.Is(err, skilllocal.ErrSkillArchiveInvalid),
			errors.Is(err, skilllocal.ErrSKILLMDMissing),
			errors.Is(err, zip.ErrChecksum),
			errors.Is(err, zip.ErrAlgorithm),
			errors.Is(err, io.ErrUnexpectedEOF),
			errors.As(err, &corruptZip):
			writeCodedAPIError(w, http.StatusBadRequest, "skill_archive_invalid",
				"Upload failed. Make sure the ZIP contains one skill with a SKILL.md file that includes a name and description in YAML frontmatter, then try again.")
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h *Handler) handleSkillTree(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Query().Has("remote_path") {
		h.handleRemoteSkillBrowse(w, r, false)
		return
	}
	path := r.URL.Query().Get("path")
	rootPath, err := isSkillRootPath(path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if rootPath {
		root, err := skilllocal.SkillsRoot()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		listing, err := mergedSkillRootListing(root)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, listing)
		return
	}
	h.handleSkillBrowse(
		w,
		r,
		func(root, path string) (any, error) {
			return filebrowse.List(root, path)
		},
		func(source skillsystem.SkillSource, path string) (any, error) {
			return filebrowse.ListFS(source.FS, source.RootPath, path)
		},
	)
}

func (h *Handler) handleSkillByName(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	root, err := skilllocal.SkillsRoot()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	name := chi.URLParam(r, "name")
	if _, err := skilllocal.ResolveDir(root, name); err != nil {
		if skillsystem.IsName(name) && (errors.Is(err, os.ErrNotExist) || errors.Is(err, skilllocal.ErrSkillInvalid)) {
			http.Error(w, "system skill is read-only", http.StatusForbidden)
			return
		}
	}
	if err := skilllocal.Delete(root, name); err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			http.Error(w, err.Error(), http.StatusNotFound)
		default:
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleSkillFile(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Query().Has("remote_path") {
		h.handleRemoteSkillBrowse(w, r, true)
		return
	}
	h.handleSkillBrowse(
		w,
		r,
		func(root, path string) (any, error) {
			return filebrowse.ReadFile(root, path)
		},
		func(source skillsystem.SkillSource, path string) (any, error) {
			return filebrowse.ReadFileFS(source.FS, source.RootPath, path)
		},
	)
}

func (h *Handler) handleSkillBrowse(
	w http.ResponseWriter,
	r *http.Request,
	browseLocal func(root, path string) (any, error),
	browseSystem func(source skillsystem.SkillSource, path string) (any, error),
) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	root, err := skilllocal.SkillsRoot()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	root = strings.TrimSpace(root)
	if root == "" {
		http.Error(w, "skills root is required", http.StatusInternalServerError)
		return
	}
	path := r.URL.Query().Get("path")
	name, err := skillsystem.NameFromRelativePath(path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if found, err := skilllocal.Discovered(root, name); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	} else if found != nil {
		// Rebase the request onto its registered skill, preserving the public path.
		// The bounded browser must be rooted at the skill itself, not its parent's other data.
		suffix := strings.TrimPrefix(strings.TrimPrefix(path, name), "/")
		value, err := browseLocal(found.Path, suffix)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch item := value.(type) {
		case apitypes.WorkspaceFile:
			item.Path = path
			value = item
		case apitypes.WorkspaceListing:
			item.Path = path
			for i := range item.Entries {
				item.Entries[i].Path = name + "/" + item.Entries[i].Path
				item.Entries[i].Depth++
			}
			value = item
		}
		writeJSON(w, http.StatusOK, value)
		return
	}

	if useSystem, err := shouldBrowseSystemSkill(root, path); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	} else if useSystem {
		source := skillsystem.RootSource()
		value, err := browseSystem(source, path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, value)
		return
	}
	value, err := browseLocal(root, path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func listSkills(root string) ([]skillsystem.SkillSummary, error) {
	itemsByName := map[string]skillsystem.SkillSummary{}
	systemItems, err := skillsystem.List()
	if err != nil {
		return nil, err
	}
	for _, item := range systemItems {
		itemsByName[item.Name] = item
	}
	localItems, err := skilllocal.List(root)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	} else {
		for _, item := range localItems {
			itemsByName[item.Name] = skillsystem.SkillSummary{
				Install:     item.Install,
				Name:        item.Name,
				Description: item.Description,
				Error:       item.Error,
				Source:      item.Source,
				Discovery:   item.Discovery,
				Directory:   item.Directory,
			}
		}
	}
	items := make([]skillsystem.SkillSummary, 0, len(itemsByName))
	for _, item := range itemsByName {
		items = append(items, item)
	}
	slices.SortFunc(items, func(left, right skillsystem.SkillSummary) int {
		return strings.Compare(left.Name, right.Name)
	})
	return items, nil
}

func (h *Handler) handleSkillRescan(w http.ResponseWriter, r *http.Request) {
	root, err := skilllocal.SkillsRoot()
	if err == nil {
		_, err = discovery.Rescan(root)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	items, err := listSkills(root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func mergedSkillRootListing(root string) (apitypes.WorkspaceListing, error) {
	listing := apitypes.WorkspaceListing{
		Kind: "dir",
		Path: "",
	}
	localSkillNames := map[string]struct{}{}
	discoveredNames := map[string]bool{}
	if localItems, err := skilllocal.List(root); err == nil {
		for _, item := range localItems {
			localSkillNames[item.Name] = struct{}{}
			if item.Discovery != nil {
				discoveredNames[item.Name] = true
				listing.Entries = append(listing.Entries, apitypes.WorkspaceEntry{Name: item.Name, Path: item.Name, Type: "dir"})
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return apitypes.WorkspaceListing{}, err
	}
	if localListing, err := filebrowse.List(root, ""); err == nil {
		for _, entry := range localListing.Entries {
			if _, ok := localSkillNames[topLevelWorkspacePath(entry.Path)]; ok {
				if discoveredNames[topLevelWorkspacePath(entry.Path)] {
					continue
				}
				listing.Entries = append(listing.Entries, entry)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return apitypes.WorkspaceListing{}, err
	}

	systemSource := skillsystem.RootSource()
	systemListing, err := filebrowse.ListFS(systemSource.FS, systemSource.RootPath, "")
	if err != nil {
		return apitypes.WorkspaceListing{}, err
	}
	for _, entry := range systemListing.Entries {
		if _, ok := localSkillNames[topLevelWorkspacePath(entry.Path)]; ok {
			continue
		}
		listing.Entries = append(listing.Entries, entry)
	}
	slices.SortFunc(listing.Entries, func(left, right apitypes.WorkspaceEntry) int {
		return strings.Compare(left.Path, right.Path)
	})
	return listing, nil
}

func shouldBrowseSystemSkill(root, relativePath string) (bool, error) {
	name, err := skillsystem.NameFromRelativePath(relativePath)
	if err != nil || name == "" {
		return false, err
	}
	if _, err := skilllocal.ResolveDir(root, name); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, skilllocal.ErrSkillInvalid) {
		return false, err
	} else if errors.Is(err, skilllocal.ErrSkillInvalid) && !skillsystem.IsName(name) {
		return false, err
	}
	return skillsystem.IsName(name), nil
}

func isSkillRootPath(relativePath string) (bool, error) {
	name, err := skillsystem.NameFromRelativePath(relativePath)
	if err != nil {
		return false, err
	}
	return name == "", nil
}

func topLevelWorkspacePath(value string) string {
	value = strings.Trim(value, "/")
	if value == "" {
		return ""
	}
	if before, _, ok := strings.Cut(value, "/"); ok {
		return before
	}
	return value
}

func (h *Handler) handleDiscoveryAcknowledge(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Keys []string `json:"keys"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&payload); err != nil {
		http.Error(w, "invalid keys", http.StatusBadRequest)
		return
	}
	root, err := skilllocal.SkillsRoot()
	if err == nil {
		err = discovery.Acknowledge(root, payload.Keys)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
