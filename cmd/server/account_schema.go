package main

import (
	"database/sql"
)

func initializeAccounts(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
 CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY AUTOINCREMENT,username TEXT UNIQUE NOT NULL,password_hash TEXT NOT NULL,created_at TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS sessions(token TEXT PRIMARY KEY,user_id INTEGER NOT NULL,created_at TEXT NOT NULL,expires_at TEXT,revoked_at TEXT,FOREIGN KEY(user_id) REFERENCES users(id));
 CREATE TABLE IF NOT EXISTS command_logs(id INTEGER PRIMARY KEY AUTOINCREMENT,user_id INTEGER NOT NULL,command_type TEXT NOT NULL,prompt TEXT NOT NULL,target TEXT,created_at TEXT NOT NULL,FOREIGN KEY(user_id) REFERENCES users(id));
 CREATE TABLE IF NOT EXISTS managed_servers(id INTEGER PRIMARY KEY AUTOINCREMENT,name TEXT UNIQUE NOT NULL,host TEXT NOT NULL,port INTEGER NOT NULL DEFAULT 22,username TEXT,group_name TEXT NOT NULL DEFAULT 'web',inventory TEXT NOT NULL DEFAULT 'lab',tags TEXT,notes TEXT,created_at TEXT NOT NULL,updated_at TEXT);
 CREATE TABLE IF NOT EXISTS k8s_clusters(id INTEGER PRIMARY KEY AUTOINCREMENT,name TEXT UNIQUE NOT NULL,kubeconfig TEXT,context TEXT,namespace TEXT,labels TEXT,notes TEXT,created_at TEXT NOT NULL,updated_at TEXT);
 CREATE TABLE IF NOT EXISTS openstack_clouds(id INTEGER PRIMARY KEY AUTOINCREMENT,name TEXT UNIQUE NOT NULL,clouds_file TEXT,cloud TEXT,region TEXT,interface TEXT,labels TEXT,notes TEXT,created_at TEXT NOT NULL,updated_at TEXT);
 `)
	if err != nil {
		return err
	}
	rows, err := tx.Query("PRAGMA table_info(sessions)")
	if err != nil {
		return err
	}
	names := map[string]bool{}
	for rows.Next() {
		var id, notNull, pk int
		var name, kind string
		var defaultValue any
		if err = rows.Scan(&id, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
			break
		}
		names[name] = true
	}
	rows.Close()
	if err != nil {
		return err
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	for _, name := range []string{"expires_at", "revoked_at"} {
		if !names[name] {
			if _, err = tx.Exec("ALTER TABLE sessions ADD COLUMN " + name + " TEXT"); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
