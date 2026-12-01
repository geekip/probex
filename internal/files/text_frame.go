package files

import (
	"encoding/binary"
	"errors"
	"io"
)

const textChunk = 32 << 10

func writeTextChunk(w io.Writer, data []byte) error {
	if len(data) > textChunk {
		return errors.New("text chunk too large")
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	_, err := w.Write(data)
	return err
}

// ReadTextChunk returns EOF after the zero-length end marker. The next frame
// carries the final digest and encoding or a validation failure.
func ReadTextChunk(r io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		if err == io.EOF {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 {
		return nil, io.EOF
	}
	if n > textChunk {
		return nil, errors.New("invalid text chunk length")
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}
