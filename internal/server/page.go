package server

import (
	"bytes"
	"html"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"probex/internal/protocol"
	"probex/web"
)

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		http.Error(w, "method not allowed", 405)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'")
	files, err := fs.Sub(web.Assets, "dist")
	if err != nil {
		http.Error(w, "embedded files unavailable", 500)
		return
	}
	id, nodeRoute := strings.CutPrefix(r.URL.Path, "/node/")
	if r.URL.Path == "/" || r.URL.Path == "/login" || nodeRoute && (id == protocol.LocalNodeID || protocol.ValidNodeID(id)) {
		index, err := fs.ReadFile(files, "index.html")
		if err != nil {
			http.Error(w, "embedded page unavailable", http.StatusInternalServerError)
			return
		}
		title := html.EscapeString(s.settings.current().Browser.Title)
		index = bytes.Replace(index, []byte("<title>Probex</title>"), []byte("<title>"+title+"</title>"), 1)
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
		return
	}
	http.FileServer(http.FS(files)).ServeHTTP(w, r)
}
