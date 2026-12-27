package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type jobTemplate struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Source jobRecord       `json:"source"`
	Files  []generatedFile `json:"files"`
}

func templateFiles(source jobRecord) ([]generatedFile, error) {
	if !inventoryName.MatchString(source.ID) || source.ID == "." || source.ID == ".." {
		return nil, errors.New("Invalid source job")
	}
	root := filepath.Join(setting("DATA_DIR", "data"), "jobs", source.ID)
	entry := "playbook.yml"
	if _, err := os.Stat(filepath.Join(root, "site.yml")); err == nil {
		entry = "site.yml"
	}
	out := []generatedFile{}
	total := 0
	appendFile := func(path string) error {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("Invalid template file")
		}
		if info.Size() > 4<<20 || total+int(info.Size()) > 16<<20 {
			return errors.New("Template size exceeded")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out = append(out, generatedFile{Path: filepath.ToSlash(rel), Content: string(data)})
		total += len(data)
		return nil
	}
	if err := appendFile(filepath.Join(root, entry)); err != nil {
		return nil, err
	}
	if entry == "site.yml" {
		err := filepath.WalkDir(filepath.Join(root, "roles"), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			return appendFile(path)
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (a *accounts) materializeTemplate(ctx context.Context, t jobTemplate) (jobRecord, error) {
	return materializeTemplate(ctx, a.roles, t)
}

type jobQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func materializeTemplate(ctx context.Context, db jobQuery, t jobTemplate) (jobRecord, error) {
	token, err := randomHex(4)
	if err != nil {
		return jobRecord{}, err
	}
	id := "job-" + time.Now().UTC().Format("20060102150405") + "-" + token
	root := filepath.Join(setting("DATA_DIR", "data"), "jobs", id)
	if err = os.Mkdir(root, 0700); err != nil {
		if os.IsNotExist(err) {
			err = os.MkdirAll(root, 0700)
		}
		if err != nil {
			return jobRecord{}, err
		}
	}
	input := generationInput{Title: t.Name, Inventory: t.Source.Inventory, Group: t.Source.Group, Prompt: t.Source.Prompt, Constraints: t.Source.Constraints, Mode: "auto"}
	if err = writeArtifactJSON(root, "request.json", input); err != nil {
		return jobRecord{}, err
	}
	if err = os.WriteFile(filepath.Join(root, "prompt.txt"), []byte(input.Prompt), 0600); err != nil {
		return jobRecord{}, err
	}
	for _, file := range t.Files {
		rel := filepath.FromSlash(file.Path)
		if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
			return jobRecord{}, errors.New("Unsafe template file")
		}
		dest := filepath.Join(root, rel)
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return jobRecord{}, err
		}
		if err = os.WriteFile(dest, []byte(file.Content), 0600); err != nil {
			return jobRecord{}, err
		}
	}
	if err = writeArtifactJSON(root, "llm_bundle.json", map[string]any{"summary": "템플릿으로 생성", "files": t.Files}); err != nil {
		return jobRecord{}, err
	}
	return scanJob(db.QueryRow(ctx, `INSERT INTO jobs(job_id,title,prompt,inventory,group_name,constraints,status,summary,generated_yaml,validation_summary,dryrun_summary,run_summary)
 VALUES($1,$2,$3,$4,$5,$6,'GENERATED','템플릿으로 생성',$7,'','','') RETURNING `+jobColumns, id, t.Name, t.Source.Prompt, t.Source.Inventory, t.Source.Group, strings.Join(t.Source.Constraints, "\n"), t.Source.YAML))
}

func (a *accounts) serveTemplates(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/job-templates"
	if a.roles == nil || r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/")
	list := r.URL.Path == prefix && r.Method == "GET"
	create := r.URL.Path == prefix && r.Method == "POST"
	launch := len(parts) == 2 && parts[1] == "launch" && r.Method == "POST"
	remove := r.URL.Path != prefix && len(parts) == 1 && r.Method == "DELETE"
	if !list && !create && !launch && !remove {
		return false
	}
	user, ok := a.authorize(w, r, false)
	if !ok {
		return true
	}
	ctx := r.Context()
	if list {
		rows, err := a.roles.Query(ctx, "SELECT id,name,source_job_id,inventory,group_name,created_at FROM job_templates ORDER BY created_at DESC")
		if err != nil {
			authError(w, 503, "Template storage unavailable")
			return true
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, name, source, inventory, group string
			var created time.Time
			if err = rows.Scan(&id, &name, &source, &inventory, &group, &created); err != nil {
				break
			}
			items = append(items, map[string]any{"id": id, "name": name, "source_job_id": source, "inventory": inventory, "group_name": group, "created_at": created})
		}
		if err != nil || rows.Err() != nil {
			authError(w, 503, "Template storage unavailable")
			return true
		}
		writeJSON(w, 200, map[string]any{"items": items})
		return true
	}
	if create {
		var input struct {
			Name  string `json:"name"`
			JobID string `json:"job_id"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Name) == "" || len([]rune(input.Name)) > 255 {
			authError(w, 422, "Invalid template name")
			return true
		}
		source, err := scanJob(a.roles.QueryRow(ctx, "SELECT "+jobColumns+" FROM jobs WHERE job_id=$1", input.JobID))
		if err != nil {
			authError(w, 404, "Job not found")
			return true
		}
		if source.Status != "VALIDATED" && source.Status != "DRYRUN_OK" && source.Status != "APPROVED" && source.Status != "SUCCESS" {
			authError(w, 409, "Template requires a validated job")
			return true
		}
		files, err := templateFiles(source)
		if err != nil {
			authError(w, 400, "Template source files unavailable")
			return true
		}
		id, err := randomHex(16)
		if err != nil {
			authError(w, 500, "Template creation failed")
			return true
		}
		t := jobTemplate{ID: id, Name: strings.TrimSpace(input.Name), Source: source, Files: files}
		if _, err = a.roles.Exec(ctx, "INSERT INTO job_templates(id,name,source_job_id,inventory,group_name,owner,payload) VALUES($1,$2,$3,$4,$5,$6,$7)", id, t.Name, source.ID, source.Inventory, source.Group, user, t); err != nil {
			authError(w, 503, "Template storage unavailable")
			return true
		}
		writeJSON(w, 201, map[string]string{"id": id, "name": t.Name})
		return true
	}
	if remove {
		result, err := a.roles.Exec(ctx, "DELETE FROM job_templates WHERE id=$1", parts[0])
		if err != nil {
			authError(w, 503, "Template storage unavailable")
			return true
		}
		if result.RowsAffected() == 0 {
			authError(w, 404, "Template not found")
			return true
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return true
	}
	var t jobTemplate
	err := a.roles.QueryRow(ctx, "SELECT payload FROM job_templates WHERE id=$1", parts[0]).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		authError(w, 404, "Template not found")
		return true
	}
	if err != nil {
		authError(w, 503, "Template storage unavailable")
		return true
	}
	job, err := a.materializeTemplate(ctx, t)
	if err != nil {
		authError(w, 500, "Template launch failed")
		return true
	}
	writeJSON(w, 201, job)
	return true
}
