// Package webtext formats business messages at the Web boundary.
package webtext

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"golang.org/x/text/language"
)

//go:embed messages.json
var messages []byte

var catalog = struct {
	Codes, Messages, Details, English map[string]string
}{}

func init() {
	if err := json.Unmarshal(messages, &catalog); err != nil {
		panic(err)
	}
}

func Chinese(r *http.Request) bool {
	if lang := r.URL.Query().Get("lang"); lang == "zh" || lang == "en" {
		return lang == "zh"
	}
	tags, _, _ := language.ParseAcceptLanguage(r.Header.Get("Accept-Language"))
	for _, tag := range tags {
		base, _ := tag.Base()
		switch base.String() {
		case "zh":
			return true
		case "en":
			return false
		}
	}
	return false
}

func Message(chinese bool, code, english string) string {
	if english == "" {
		return ""
	}
	if chinese {
		if text := catalog.Messages[english]; text != "" {
			return text
		}
		if text := catalog.Codes[code]; text != "" {
			return text
		}
	} else if text := catalog.English[code]; text != "" {
		return text
	}
	return english
}

func Detail(chinese bool, code, english, key string, args []string) string {
	if template := catalog.Details[key]; template != "" {
		if !chinese {
			return english
		}
		pairs := make([]string, 0, 2*len(args))
		for i, arg := range args {
			pairs = append(pairs, "{"+strconv.Itoa(i)+"}", arg)
		}
		return strings.NewReplacer(pairs...).Replace(template)
	}
	return Message(chinese, code, english)
}
