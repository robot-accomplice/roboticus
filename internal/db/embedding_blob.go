package db

import (
	"encoding/binary"
	"math"
)

// EmbeddingToBlob serializes a []float32 embedding vector to little-endian bytes.
func EmbeddingToBlob(embedding []float32) []byte {
	if len(embedding) == 0 {
		return []byte{}
	}
	var buf []byte
	for _, v := range embedding {
		buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(v))
	}
	return buf
}

// BlobToEmbedding deserializes a BLOB back to []float32.
func BlobToEmbedding(blob []byte) []float32 {
	n := len(blob) / 4
	result := make([]float32, n)
	for i := 0; i < n; i++ {
		bits := binary.LittleEndian.Uint32(blob[i*4:])
		result[i] = math.Float32frombits(bits)
	}
	return result
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
