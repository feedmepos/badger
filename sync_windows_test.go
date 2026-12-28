//go:build windows

/*
 * SPDX-FileCopyrightText: © Hypermode Inc. <hello@hypermode.com>
 * SPDX-License-Identifier: Apache-2.0
 */

package badger

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// TestPowerCut opens what a power cut would leave of a running database.
//
// NTFS records how much of a file it has been given. Data that only exists in
// the process's mappings is not part of that, and reads as zeros once the
// process and the system are gone. Before ITS-003475 that was every table: the
// MANIFEST listed files that were full-length and all zeros, and Badger
// panicked on opening them.
func TestPowerCut(t *testing.T) {
	dir, err := os.MkdirTemp("", "badger-power-cut")
	require.NoError(t, err)
	defer removeDir(dir)

	// SyncWrites is off, as in goodb. The logs are smaller than by default, as
	// copyValidData reads and writes all of their preallocated size.
	opt := getTestOptions(dir).WithMemTableSize(8 << 20).WithValueLogFileSize(8 << 20)
	db, err := Open(opt)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	put := func(prefix string) {
		for i := 0; i < 100; i++ {
			txnSet(t, db, []byte(fmt.Sprintf("%s-%03d", prefix, i)), bytes.Repeat([]byte(prefix), 100), 0)
		}
	}
	put("table")
	// Dropping a key flushes the memtable, so that the keys above are in a table.
	txnSet(t, db, []byte("marker"), nil, 0)
	require.NoError(t, db.DropPrefix([]byte("marker")))
	tables := db.Tables()
	require.NotEmpty(t, tables)

	put("synced")
	start := time.Now()
	require.NoError(t, db.Sync())
	t.Logf("Sync took %v", time.Since(start))

	copied := t.TempDir()
	copyValidData(t, dir, copied)
	for _, tbl := range tables {
		name := fmt.Sprintf("%06d.sst", tbl.ID)
		data, err := os.ReadFile(filepath.Join(copied, name))
		require.NoError(t, err)
		zeros := bytes.Count(data, []byte{0})
		t.Logf("%s after the power cut: %d bytes, %d of them zero", name, len(data), zeros)
		require.Less(t, zeros, len(data), "%s never reached the disk", name)
	}

	after, err := Open(opt.WithDir(copied).WithValueDir(copied))
	require.NoError(t, err)
	defer func() { require.NoError(t, after.Close()) }()
	require.NoError(t, after.VerifyChecksum())
	for _, prefix := range []string{"table", "synced"} {
		require.NoError(t, after.View(func(txn *Txn) error {
			for i := 0; i < 100; i++ {
				item, err := txn.Get([]byte(fmt.Sprintf("%s-%03d", prefix, i)))
				require.NoError(t, err, "%s-%03d", prefix, i)
				require.Equal(t, bytes.Repeat([]byte(prefix), 100), getItemValue(t, item))
			}
			return nil
		}))
	}
}

func TestSyncCoversMemtablesWaitingToBeFlushed(t *testing.T) {
	dir, err := os.MkdirTemp("", "badger-sync")
	require.NoError(t, err)
	defer removeDir(dir)
	db, err := Open(getTestOptions(dir))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	txnSet(t, db, []byte("key"), []byte("value"), 0)
	// Replace the memtable as ensureRoomForWrite does, with a flusher that has
	// not come to it yet.
	db.lock.Lock()
	waiting := db.mt
	db.imm = append(db.imm, waiting)
	db.mt, err = db.newMemTable()
	db.lock.Unlock()
	// Close only flushes what is in flushChan. Without this, a failure below
	// would leave the WAL mapped, and Windows would not remove the directory.
	defer func() { db.flushChan <- waiting }()
	require.NoError(t, err)

	require.NoError(t, db.Sync())
	// All of the WAL, not only its first pages.
	require.GreaterOrEqual(t, validDataLength(t, waiting.wal.path), int64(waiting.wal.writeAt))
}

// copyValidData copies the files in src to dst with only the data NTFS has been
// given. The rest of each file is zeros.
func copyValidData(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	require.NoError(t, err)
	for _, e := range entries {
		if e.Name() == lockFile {
			continue // exists only while the database is open
		}
		path := filepath.Join(src, e.Name())
		valid := validDataLength(t, path)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		t.Logf("%s: %d of %d bytes are on the disk", e.Name(), valid, len(data))
		clear(data[min(valid, int64(len(data))):])
		require.NoError(t, os.WriteFile(filepath.Join(dst, e.Name()), data, 0600))
	}
}

// validDataLength returns how many bytes of the file, from its start, NTFS has
// been given.
func validDataLength(t *testing.T, path string) int64 {
	t.Helper()
	const fsctlQueryFileRegions = 0x90284
	const usageValidCachedData = 1 // the usage NTFS supports

	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	fi, err := f.Stat()
	require.NoError(t, err)

	type region struct {
		offset, length int64
		usage, _       uint32
	}
	in := region{length: fi.Size(), usage: usageValidCachedData}
	var out struct {
		flags, total, count, _ uint32
		regions                [16]region
	}
	var n uint32
	err = windows.DeviceIoControl(windows.Handle(f.Fd()), fsctlQueryFileRegions,
		(*byte)(unsafe.Pointer(&in)), uint32(unsafe.Sizeof(in)),
		(*byte)(unsafe.Pointer(&out)), uint32(unsafe.Sizeof(out)), &n, nil)
	if err == windows.ERROR_INVALID_FUNCTION || err == windows.ERROR_NOT_SUPPORTED {
		t.Skipf("the file system of %s does not report valid data: %v", path, err)
	}
	require.NoError(t, err)
	var valid int64
	for _, r := range out.regions[:out.count] {
		if r.usage&usageValidCachedData != 0 {
			valid = max(valid, r.offset+r.length)
		}
	}
	return valid
}
