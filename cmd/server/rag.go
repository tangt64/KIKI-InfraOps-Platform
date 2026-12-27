package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type logFileReport struct {
	Filename    string                    `json:"filename"`
	Lines       int                       `json:"line_count"`
	Errors      int                       `json:"error_count"`
	Warnings    int                       `json:"warning_count"`
	Success     int                       `json:"success_count"`
	Recent      []string                  `json:"recent_lines"`
	Significant []string                  `json:"significant_lines"`
	Recap       map[string]map[string]int `json:"recap"`
}
type logReport struct {
	JobID    string          `json:"job_id"`
	Count    int             `json:"log_count"`
	Lines    int             `json:"total_lines"`
	Errors   int             `json:"error_count"`
	Warnings int             `json:"warning_count"`
	Success  int             `json:"success_count"`
	Status   string          `json:"status"`
	Files    []logFileReport `json:"files"`
}

var recapPattern = regexp.MustCompile(`(\S+)\s*:\s*ok=(\d+)\s+changed=(\d+)\s+unreachable=(\d+)\s+failed=(\d+)\s+skipped=(\d+)\s+rescued=(\d+)\s+ignored=(\d+)`)
var queryTerms = regexp.MustCompile(`[A-Za-z0-9_.:/-]+`)

func containsAny(text string, patterns ...string) bool {
	for _, pattern := range patterns {
		if strings.Contains(text, pattern) {
			return true
		}
	}
	return false
}

func splitLog(data []byte) []string {
	value := strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if value == "" {
		return []string{}
	}
	return strings.Split(value, "\n")
}

func analyzeLogs(id, dir string) (logReport, error) {
	report := logReport{JobID: id, Status: "no_logs", Files: []logFileReport{}}
	paths, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil {
		return report, err
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return report, err
		}
		lines := splitLog(data)
		file := logFileReport{Filename: filepath.Base(path), Lines: len(lines), Recent: []string{}, Significant: []string{}, Recap: map[string]map[string]int{}}
		for i, line := range lines {
			lower := strings.ToLower(line)
			failed := containsAny(lower, "error", "fatal", "failed", "unreachable", "traceback", "exception")
			warning := containsAny(lower, "warning", "warn", "deprecated", "skipping")
			success := containsAny(lower, "ok:", "changed:", "success", "passed")
			if match := recapPattern.FindStringSubmatch(line); len(match) == 9 {
				counts := map[string]int{}
				for j, key := range []string{"ok", "changed", "unreachable", "failed", "skipped", "rescued", "ignored"} {
					counts[key], _ = strconv.Atoi(match[j+2])
				}
				file.Recap[match[1]] = counts
				failed = counts["failed"] > 0 || counts["unreachable"] > 0
				warning = counts["rescued"] > 0 || counts["ignored"] > 0
				success = !failed && counts["ok"] > 0
			}
			if failed {
				file.Errors++
			}
			if warning {
				file.Warnings++
			}
			if success {
				file.Success++
			}
			if (failed || warning) && len(file.Significant) < 40 {
				file.Significant = append(file.Significant, fmt.Sprintf("%d: %s", i+1, redactText(line)))
			}
			if i >= len(lines)-80 {
				file.Recent = append(file.Recent, redactText(line))
			}
		}
		report.Files = append(report.Files, file)
		report.Count++
		report.Lines += file.Lines
		report.Errors += file.Errors
		report.Warnings += file.Warnings
		report.Success += file.Success
	}
	if report.Count > 0 {
		report.Status = "healthy"
	}
	if report.Warnings > 0 {
		report.Status = "warnings"
	}
	if report.Errors > 0 {
		report.Status = "needs_attention"
	}
	return report, nil
}

type ragChunk struct {
	Filename string    `json:"filename"`
	Start    int       `json:"start_line"`
	End      int       `json:"end_line"`
	Text     string    `json:"text"`
	Vector   []float64 `json:"vector,omitempty"`
	Score    float64   `json:"score"`
}

func keywordScore(text, query string) float64 {
	lower := strings.ToLower(text)
	terms := map[string]bool{}
	for _, term := range queryTerms.FindAllString(strings.ToLower(query), -1) {
		if len(term) >= 3 {
			terms[term] = true
		}
	}
	score := float64(0)
	for term := range terms {
		if strings.Contains(lower, term) {
			score++
		}
	}
	for _, marker := range []string{"error", "failed", "fatal", "exception", "traceback", "unreachable", "denied", "timeout"} {
		if strings.Contains(lower, marker) {
			score += 3
		}
	}
	return score
}

func embeddingQuery(ctx context.Context, model string, dimensions int, query string) ([]float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	data, _ := json.Marshal(map[string]any{"model": model, "dimensions": dimensions, "query": redactText(query)})
	cmd := exec.CommandContext(ctx, setting("KIKI_EMBEDDING_PYTHON", "python"), "scripts/embed_query.py")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var vector []float64
	err = json.Unmarshal(out, &vector)
	return vector, err
}

func (a *accounts) retrieveRAGChunks(ctx context.Context, id, dir, query string, limit int) []ragChunk {
	limit = max(1, min(limit, 50))
	var index struct {
		Model      string     `json:"model"`
		Dimensions int        `json:"dimensions"`
		Chunks     []ragChunk `json:"chunks"`
	}
	chunks := []ragChunk{}
	var vector []float64
	var vectorModel string
	backend := setting("RAG_BACKEND", "auto")
	if a.roles != nil && (backend == "auto" || backend == "pgvector") {
		var model string
		if err := a.roles.QueryRow(ctx, `SELECT model FROM log_embeddings WHERE job_id=$1 ORDER BY id LIMIT 1`, id).Scan(&model); err == nil && model != "" {
			if v, err := embeddingQuery(ctx, model, integerSetting("EMBEDDING_DIMENSIONS", 384), query); err == nil {
				vector, vectorModel = v, model
				literal, _ := json.Marshal(v)
				rows, err := a.roles.Query(ctx, `SELECT filename,start_line,end_line,content,1-(embedding <=> CAST($2 AS vector)) FROM log_embeddings WHERE job_id=$1 AND model=$3 ORDER BY embedding <=> CAST($2 AS vector) LIMIT $4`, id, string(literal), model, limit)
				if err == nil {
					for rows.Next() {
						var chunk ragChunk
						if err = rows.Scan(&chunk.Filename, &chunk.Start, &chunk.End, &chunk.Text, &chunk.Score); err != nil {
							break
						}
						chunks = append(chunks, chunk)
					}
					rows.Close()
					if err != nil || rows.Err() != nil {
						chunks = nil
					}
				}
			}
		}
	}
	if len(chunks) == 0 {
		if data, err := os.ReadFile(filepath.Join(dir, "log_vector_index.json")); err == nil && json.Unmarshal(data, &index) == nil && index.Model != "" && index.Dimensions > 0 {
			if vectorModel != index.Model || len(vector) != index.Dimensions {
				vector, _ = embeddingQuery(ctx, index.Model, index.Dimensions, query)
			}
			if len(vector) == index.Dimensions {
				for _, chunk := range index.Chunks {
					if len(chunk.Vector) != len(vector) {
						continue
					}
					score := keywordScore(chunk.Text, query)
					for i, v := range vector {
						score += v * chunk.Vector[i]
					}
					if score > 0 {
						chunk.Score = score
						chunks = append(chunks, chunk)
					}
				}
			}
		}
	}
	if len(chunks) == 0 {
		paths, _ := filepath.Glob(filepath.Join(dir, "*.log"))
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			lines := splitLog(data)
			for start := 0; start < len(lines); start += 68 {
				end := min(start+80, len(lines))
				text := redactText(strings.Join(lines[start:end], "\n"))
				score := keywordScore(text, query)
				if score > 0 {
					chunks = append(chunks, ragChunk{Filename: filepath.Base(path), Start: start + 1, End: end, Text: text, Score: score})
				}
			}
		}
	}
	sort.SliceStable(chunks, func(i, j int) bool { return chunks[i].Score > chunks[j].Score })
	if len(chunks) > limit {
		chunks = chunks[:limit]
	}
	for i := range chunks {
		chunks[i].Vector = nil
		chunks[i].Text = redactText(chunks[i].Text)
		chunks[i].Score = math.Round(chunks[i].Score*10000) / 10000
	}
	return chunks
}

func (a *accounts) retrieveRAG(ctx context.Context, id, dir, query string) string {
	sections := []string{}
	for _, chunk := range a.retrieveRAGChunks(ctx, id, dir, query, 8) {
		sections = append(sections, fmt.Sprintf("File: %s lines %d-%d score=%g\n%s", chunk.Filename, chunk.Start, chunk.End, chunk.Score, redactText(chunk.Text)))
	}
	return strings.Join(sections, "\n\n---\n\n")
}

func (a *accounts) serveRAG(w http.ResponseWriter, r *http.Request) bool {
	if a.roles == nil || !strings.HasPrefix(r.URL.Path, "/api/jobs/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/jobs/"), "/")
	if len(parts) != 3 || parts[1] != "logs" || !(r.Method == "GET" && (parts[2] == "analysis" || parts[2] == "rag-context") || r.Method == "POST" && parts[2] == "vector-index") {
		return false
	}
	if _, ok := a.authorize(w, r, false); !ok {
		return true
	}
	id := parts[0]
	if !inventoryName.MatchString(id) || id == "." || id == ".." {
		authError(w, 404, "Job not found")
		return true
	}
	job, err := scanJob(a.roles.QueryRow(r.Context(), "SELECT "+jobColumns+" FROM jobs WHERE job_id=$1", id))
	if err != nil {
		authError(w, 404, "Job not found")
		return true
	}
	dir := filepath.Join(setting("DATA_DIR", "data"), "jobs", id)
	if parts[2] == "vector-index" {
		a.buildVectorIndex(w, r, id, dir)
		return true
	}
	report, err := analyzeLogs(id, dir)
	if err != nil {
		authError(w, 500, "Log analysis failed")
		return true
	}
	if parts[2] == "analysis" {
		writeJSON(w, 200, report)
		return true
	}
	queryParts := []string{job.Title, job.Prompt, job.Validation, job.Dryrun, job.Run}
	for _, file := range report.Files {
		queryParts = append(queryParts, file.Significant...)
	}
	query := redactText(strings.Join(queryParts, "\n"))
	contextText := a.retrieveRAG(r.Context(), id, dir, query)
	writeJSON(w, 200, map[string]any{"job_id": id, "query": query, "context": contextText, "context_available": contextText != ""})
	return true
}
