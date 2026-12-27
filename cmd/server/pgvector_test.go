package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNativePGVector(t *testing.T) {
	dsn := os.Getenv("KIKI_TEST_PGVECTOR_URL")
	if dsn == "" {
		t.Skip("set an isolated KIKI_TEST_PGVECTOR_URL")
	}
	ctx := t.Context()
	admin, err := database(ctx, dsn)
	if err != nil || admin == nil {
		t.Fatal("invalid test database")
	}
	defer admin.Close()
	suffix, err := randomHex(6)
	if err != nil {
		t.Fatal(err)
	}
	schema := "kiki_vector_test_" + suffix
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	config := admin.Config()
	config.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	t.Setenv("RAG_BACKEND", "pgvector")
	t.Setenv("EMBEDDING_DIMENSIONS", "384")
	if err = migrateNative(ctx, pool); err != nil {
		t.Fatal(err)
	}
	vector := make([]float64, 384)
	vector[0] = 1
	other := make([]float64, 384)
	other[1] = 1
	a := &accounts{roles: pool}
	count, err := a.syncVectorIndex(ctx, "test", "test-model", 384, []ragChunk{{Filename: "match.log", Start: 1, End: 2, Text: "connection timeout", Vector: vector}, {Filename: "other.log", Start: 1, End: 1, Text: "other", Vector: other}})
	if err != nil || count != 2 {
		t.Fatalf("vector sync %d: %v", count, err)
	}
	root := t.TempDir()
	stub := filepath.Join(root, "embedding-test-stub")
	raw, _ := json.Marshal(vector)
	if err = os.WriteFile(stub, []byte("#!/bin/sh\nprintf '%s\\n' '"+string(raw)+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIKI_EMBEDDING_PYTHON", stub)
	chunks := a.retrieveRAGChunks(ctx, "test", root, "timeout", 2)
	if len(chunks) != 2 || chunks[0].Filename != "match.log" || chunks[0].Score < 0.99 || chunks[1].Score != 0 {
		t.Fatal(chunks)
	}
}
