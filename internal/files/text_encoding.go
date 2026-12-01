package files

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

func encodeText(text, encoding string, bom bool) ([]byte, error) {
	if !utf8.ValidString(text) {
		return nil, errors.New("invalid UTF-8 text")
	}
	if !textCharacters(text) {
		return nil, errors.New("binary content cannot be saved as text")
	}
	switch encoding {
	case "utf-8":
		data := []byte(text)
		if bom {
			data = append(append([]byte(nil), utf8BOM...), data...)
		}
		return data, nil
	case "gbk":
		if bom {
			return nil, errors.New("GBK does not support a UTF-8 BOM")
		}
		data, err := simplifiedchinese.GBK.NewEncoder().String(text)
		if err != nil {
			return nil, fmt.Errorf("text contains a character that GBK cannot encode: %w", err)
		}
		return []byte(data), nil
	default:
		return nil, errors.New("encoding must be utf-8 or gbk")
	}
}

func textCharacters(text string) bool {
	return !strings.ContainsFunc(text, invalidTextRune)
}
