//go:build windows

/*
 * SPDX-FileCopyrightText: © Hypermode Inc. <hello@hypermode.com>
 * SPDX-License-Identifier: Apache-2.0
 */

package table

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/feedmepos/badger/v4/y"
	"github.com/feedmepos/ristretto/v2/z"
)

// TestTableIsFlushedThroughItsHandle checks that a table is only opened after
// its file handle has been flushed. Flushing the mapping (z.Msync) is not
// enough: it leaves the data in the disk's cache, which nothing that reads the
// file can tell. So the handle is closed here, which fails the flush of the
// handle and not that of the mapping.
func TestTableIsFlushedThroughItsHandle(t *testing.T) {
	opts := getTestTableOptions()
	builder := NewTableBuilder(opts)
	defer builder.Close()
	builder.Add([]byte("key-12345678"), y.ValueStruct{Value: []byte("value")}, 0)
	data := builder.Finish()

	path := filepath.Join(t.TempDir(), "000001.sst")
	mf, err := z.OpenMmapFile(path, os.O_CREATE|os.O_RDWR|os.O_EXCL, len(data))
	require.ErrorIs(t, err, z.NewFile)
	copy(mf.Data, data)
	require.NoError(t, mf.Fd.Close())
	require.NoError(t, z.Msync(mf.Data))

	_, err = syncAndOpenTable(mf, opts)
	require.ErrorIs(t, err, os.ErrClosed)
	require.ErrorContains(t, err, "while syncing")

	// The flusher retries with a new file, so this one must not stay behind.
	require.Nil(t, mf.Data, "still mapped")
	require.NoFileExists(t, path)
}
