/*
 * SPDX-FileCopyrightText: © Hypermode Inc. <hello@hypermode.com>
 * SPDX-License-Identifier: Apache-2.0
 */
package table

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/feedmepos/badger/v4/options"
	"github.com/feedmepos/badger/v4/y"
)

// Nothing may point into a table's mapping after it is gone: the Go heap can grow into its address
// range, and the garbage collector then stops the process with "found bad pointer in Go heap".
// These compare with nil directly, because require.Nil would print the unmapped bytes and crash.
func TestNoReferenceToMappingAfterUnmap(t *testing.T) {
	opts := getTestTableOptions()
	opts.Compression = options.None // The blocks then point into the mapping too.

	for name, unmap := range map[string]func(*Table) error{
		"DecrRef": func(tbl *Table) error { return tbl.DecrRef() },
		"Close":   func(tbl *Table) error { return tbl.Close(-1) },
	} {
		t.Run(name, func(t *testing.T) {
			tbl := buildTestTable(t, "key", 1000, opts)
			it := tbl.NewIterator(NOCACHE)
			it.Seek(y.KeyWithTs([]byte(key("key", 500)), 0))
			require.True(t, it.Valid())
			require.NoError(t, it.Close())
			require.NoError(t, unmap(tbl))

			require.True(t, tbl._index == nil, "index")
			require.True(t, tbl.Data == nil, "data")
			bi := &it.bi
			require.True(t, bi.block == nil && bi.data == nil && bi.baseKey == nil &&
				bi.val == nil && bi.entryOffsets == nil, "block iterator")
		})
	}
}
