package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func restore(ctx context.Context, dir, source string) error {
	lock, err := store.LockDataDir(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	destination := filepath.Join(dir, "ravens.db")
	if src, err := os.Stat(source); err != nil {
		return err
	} else if dst, err := os.Stat(destination); err == nil && os.SameFile(src, dst) {
		return fmt.Errorf("restore source must differ from the live database")
	}
	temp, err := os.MkdirTemp(dir, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	path := filepath.Join(temp, "ravens.db")
	if err := store.Backup(ctx, source, path); err != nil {
		return err
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return err
	}
	var integrity string
	err = st.DB().QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity)
	if err == nil && integrity != "ok" {
		err = fmt.Errorf("backup integrity check: %s", integrity)
	}
	if err == nil {
		_, err = hub.New(ctx, st, nil)
	}
	closeErr := st.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// Checkpoint the old database so a failed replacement still leaves it usable.
	if _, err := os.Stat(destination + "-wal"); err == nil {
		abs, err := filepath.Abs(destination)
		if err != nil {
			return err
		}
		u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}
		old, err := sql.Open("sqlite", u.String())
		if err != nil {
			return err
		}
		var busy, log, checkpointed int
		err = old.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &checkpointed)
		closeErr := old.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if busy != 0 {
			return fmt.Errorf("database is busy; stop all database users before restoring")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(destination + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Rename(path, destination); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
