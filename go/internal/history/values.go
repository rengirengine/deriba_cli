package history

// This file contains the binary format of the numbers in a row.

import (
	"encoding/binary"
	"math"

	"deriba/internal/jsonvalue"
)

func appendCount(values []byte, count int) []byte {
	return binary.LittleEndian.AppendUint32(values, uint32(count))
}

// appendNumber stores a number as a 32-bit float after rounding it to three decimals. valueReader restores
// the rounded number exactly if it is below 16,384.
func appendNumber(values []byte, number float64) []byte {
	return binary.LittleEndian.AppendUint32(values, math.Float32bits(float32(jsonvalue.Rounded(number))))
}

// valueReader reads the values of a row in sequence.
type valueReader struct {
	remaining []byte
}

func (reader *valueReader) bytes(count int) []byte {
	bytes := reader.remaining[:count]
	reader.remaining = reader.remaining[count:]
	return bytes
}

func (reader *valueReader) count() int {
	return int(binary.LittleEndian.Uint32(reader.bytes(4)))
}

// minutes reads a count of known minutes from a link row.
func (reader *valueReader) minutes() int {
	minutes, length := binary.Uvarint(reader.remaining)
	reader.bytes(length)
	return int(minutes)
}

func (reader *valueReader) number() float64 {
	number := math.Float32frombits(binary.LittleEndian.Uint32(reader.bytes(4)))
	return jsonvalue.Rounded(float64(number))
}
