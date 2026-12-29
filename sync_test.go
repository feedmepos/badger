/*
 * SPDX-FileCopyrightText: © Hypermode Inc. <hello@hypermode.com>
 * SPDX-License-Identifier: Apache-2.0
 */

package badger

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSyncDoesNotKeepDroppedWAL drops everything while Sync runs. When DropAll
// returns, the WAL of the dropped memtable must be gone: opening the database
// replays every WAL it finds, so a crash would bring the dropped keys back.
func TestSyncDoesNotKeepDroppedWAL(t *testing.T) {
	dir, err := os.MkdirTemp("", "badger-sync-drop")
	require.NoError(t, err)
	defer removeDir(dir)
	db, err := Open(getTestOptions(dir).WithValueLogFileSize(16 << 20))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	// Enough data that Sync takes longer than the rest of DropAll. The values
	// are below ValueThreshold, so they go to the WAL.
	value := make([]byte, 512<<10)
	_, err = rand.Read(value)
	require.NoError(t, err)
	for round := 0; round < 5; round++ {
		for i := 0; i < 100; i++ {
			txnSet(t, db, []byte(fmt.Sprintf("key-%03d", i)), value, 0)
		}
		synced := make(chan error, 1)
		go func() { synced <- db.Sync() }()
		time.Sleep(time.Duration(round) * time.Millisecond)

		dropErr := db.DropAll()
		wals := walFiles(t, dir)
		require.NoError(t, <-synced)
		require.NoError(t, dropErr)
		require.Len(t, wals, 1, "round %d: only the new memtable may have a WAL", round)
	}
}

// TestSyncHoldsBackDrops is the same for a Sync that takes longer than any drop.
func TestSyncHoldsBackDrops(t *testing.T) {
	for name, drop := range map[string]func(*DB) error{
		"DropAll":    func(db *DB) error { return db.DropAll() },
		"DropPrefix": func(db *DB) error { return db.DropPrefix([]byte("key")) },
	} {
		t.Run(name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "badger-sync-drop")
			require.NoError(t, err)
			defer removeDir(dir)
			db, err := Open(getTestOptions(dir).WithValueLogFileSize(16 << 20))
			require.NoError(t, err)
			defer func() { require.NoError(t, db.Close()) }()
			txnSet(t, db, []byte("key"), []byte("value"), 0)

			// What syncMemTables holds while the disk works.
			db.syncLock.RLock()
			_, release := db.getMemTables()

			var wals []string
			dropped := make(chan error, 1)
			go func() {
				err := drop(db)
				wals = walFiles(t, dir)
				dropped <- err
			}()
			time.Sleep(500 * time.Millisecond) // for a drop that does not wait
			release()
			db.syncLock.RUnlock()

			require.NoError(t, <-dropped)
			require.Len(t, wals, 1, "only the new memtable may have a WAL")
		})
	}
}

func walFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*"+memFileExt))
	assert.NoError(t, err)
	return files
}
