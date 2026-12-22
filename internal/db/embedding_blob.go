package db

import (
	"encoding/binary"
	"math"
)

// EmbeddingToBlob serializes a []float32 embedding vector to little-endian bytes.
func EmbeddingToBlob(embedding []float32) []byte {
	buf := make([]byte, len(embedding)*4)
	for i, v := range embedding {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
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
