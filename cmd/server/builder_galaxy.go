package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

const galaxyAPI = "https://galaxy.ansible.com/api/v3/plugin/ansible/"
const galaxyIndex = "content/published/collections/index/"

var galaxyCollectionName = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)
var galaxyVersion = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+-]{0,79}$`)
var galaxyHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

type galaxyCollection struct {
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Highest     struct {
		Version string `json:"version"`
	} `json:"highest_version,omitempty"`
}

type galaxyDescription []string

func (description *galaxyDescription) UnmarshalJSON(data []byte) error {
	var lines []string
	if err := json.Unmarshal(data, &lines); err == nil {
		*description = lines
		return nil
	}
	var line string
	if err := json.Unmarshal(data, &line); err != nil {
		return err
	}
	*description = []string{line}
	return nil
}

func readGalaxy(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, galaxyAPI+path, nil)
	if err != nil {
		return err
	}
	response, err := galaxyHTTP.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("Galaxy request failed")
	}
	return json.NewDecoder(io.LimitReader(response.Body, 48<<20)).Decode(out)
}

func installedGalaxyVersions(ctx context.Context, collection string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	data, err := ansibleCommand(ctx, setting("ANSIBLE_GALAXY_BIN", "ansible-galaxy"), "collection", "list", "--format", "json").Output()
	var paths map[string]map[string]struct {
		Version string `json:"version"`
	}
	if err != nil || json.Unmarshal(data, &paths) != nil {
		return nil, false
	}
	versions := []string{}
	seen := map[string]bool{}
	for _, entries := range paths {
		if entry, ok := entries[collection]; ok && !seen[entry.Version] {
			seen[entry.Version] = true
			versions = append(versions, entry.Version)
		}
	}
	sort.Strings(versions)
	return versions, true
}

func (a *accounts) serveBuilderGalaxy(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/builder/galaxy" || r.Method != http.MethodGet {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	query := r.URL.Query()
	collection := strings.TrimSpace(query.Get("collection"))
	if collection == "" {
		searchGalaxy(w, r, strings.TrimSpace(query.Get("q")))
		return true
	}
	version := strings.TrimSpace(query.Get("version"))
	if !galaxyCollectionName.MatchString(collection) || (version != "" && !galaxyVersion.MatchString(version)) {
		authError(w, 400, "컬렉션 이름 또는 버전을 확인하세요.")
		return true
	}
	path := galaxyIndex + strings.ReplaceAll(collection, ".", "/") + "/"
	if version == "" {
		var release galaxyCollection
		if readGalaxy(r.Context(), path, &release) != nil || !galaxyVersion.MatchString(release.Highest.Version) {
			authError(w, 502, "Galaxy 컬렉션 버전을 읽지 못했습니다.")
			return true
		}
		version = release.Highest.Version
	}
	var bundle struct {
		Docs struct {
			Contents []struct {
				Name string `json:"content_name"`
				Type string `json:"content_type"`
				Docs struct {
					Doc struct {
						Summary     string            `json:"short_description"`
						Description galaxyDescription `json:"description"`
						Options     []struct {
							Name        string            `json:"name"`
							Type        string            `json:"type"`
							Description galaxyDescription `json:"description"`
							Required    bool              `json:"required"`
						} `json:"options"`
					} `json:"doc"`
				} `json:"doc_strings"`
			} `json:"contents"`
		} `json:"docs_blob"`
	}
	if readGalaxy(r.Context(), path+"versions/"+url.PathEscape(version)+"/docs-blob/", &bundle) != nil {
		authError(w, 502, "Galaxy 모듈 문서를 읽지 못했습니다.")
		return true
	}
	versions, versionsOK := installedGalaxyVersions(r.Context(), collection)
	local, localErr := ansibleModuleDoc(r.Context(), "-l")
	var installed map[string]string
	localOK := localErr == nil && json.Unmarshal(local, &installed) == nil
	modules := []map[string]any{}
	for _, entry := range bundle.Docs.Contents {
		name := collection + "." + entry.Name
		if entry.Type != "module" || !catalogModuleName.MatchString(name) {
			continue
		}
		doc := entry.Docs.Doc
		_, present := installed[name]
		required := []any{}
		for _, option := range doc.Options {
			if option.Required {
				required = append(required, option)
			}
		}
		modules = append(modules, map[string]any{"name": name, "summary": doc.Summary, "description": doc.Description,
			"required": required, "installed": present, "builder_supported": present && catalogModuleName.MatchString(name)})
	}
	writeJSON(w, 200, map[string]any{"collection": collection, "version": version, "installed_versions": versions,
		"versions_known": versionsOK, "installation_known": localOK, "modules": modules})
	return true
}

func searchGalaxy(w http.ResponseWriter, r *http.Request, term string) {
	if len(term) < 2 || len(term) > 100 {
		authError(w, 400, "컬렉션 검색어를 2~100자로 입력하세요.")
		return
	}
	if catalogModuleName.MatchString(term) {
		term = term[:strings.LastIndex(term, ".")]
	}
	if galaxyCollectionName.MatchString(term) {
		var found galaxyCollection
		if readGalaxy(r.Context(), galaxyIndex+strings.ReplaceAll(term, ".", "/")+"/", &found) != nil {
			authError(w, 502, "Galaxy에서 컬렉션을 찾지 못했습니다.")
			return
		}
		found.Version = found.Highest.Version
		writeJSON(w, 200, []galaxyCollection{found})
		return
	}
	params := url.Values{"q": {term}, "is_highest": {"true"}, "limit": {"20"}}
	var results struct {
		Data []struct {
			Collection galaxyCollection `json:"collection_version"`
		} `json:"data"`
	}
	if readGalaxy(r.Context(), "search/collection-versions/?"+params.Encode(), &results) != nil {
		authError(w, 502, "Galaxy 검색에 실패했습니다.")
		return
	}
	collections := []galaxyCollection{}
	seen := map[string]bool{}
	for _, item := range results.Data {
		entry := item.Collection
		name := entry.Namespace + "." + entry.Name
		if galaxyCollectionName.MatchString(name) && galaxyVersion.MatchString(entry.Version) && !seen[name] {
			seen[name] = true
			collections = append(collections, entry)
		}
	}
	writeJSON(w, 200, collections)
}
