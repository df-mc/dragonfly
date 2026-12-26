package chunk

import (
	"bytes"
	"slices"
	"testing"
)

// TestPalettedStorageRoundTrip verifies that storages of every palette size encoded
// into the same buffer are decoded unchanged.
func TestPalettedStorageRoundTrip(t *testing.T) {
	for _, e := range []Encoding{NetworkEncoding, DiskEncoding} {
		var (
			buf      bytes.Buffer
			storages []*PalettedStorage
		)
		for _, size := range sizes {
			storage := newPalettedStorage(make([]uint32, size.uint32s()), newPalette(size, []uint32{1, 2}[:min(size+1, 2)]))
			for i := range storage.indices {
				storage.indices[i] = uint32(i) * 0x9e3779b1
			}
			encodePalettedStorage(&buf, storage, nil, e, BiomePaletteEncoding)
			storages = append(storages, storage)
		}
		for _, want := range storages {
			got, err := decodePalettedStorage(&buf, e, BiomePaletteEncoding)
			if err != nil {
				t.Fatalf("%T, %v bits: %v", e, want.bitsPerIndex, err)
			}
			if !slices.Equal(got.indices, want.indices) || !slices.Equal(got.palette.values, want.palette.values) {
				t.Fatalf("%T, %v bits: decoded storage does not match", e, want.bitsPerIndex)
			}
		}
	}
}
