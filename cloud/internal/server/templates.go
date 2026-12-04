package server

import (
	"bytes"
	"embed"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/shaoyanji/agentledger/pkg/amount"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

//go:embed templates/*.html templates/app.css
var templateFS embed.FS

var funcs = template.FuncMap{
	"money": amount.Format,
	"short": func(h string) string {
		if len(h) > 16 {
			return h[:8] + "…" + h[len(h)-8:]
		}
		return h
	},
	"ts": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05Z") },
	"tsp": func(t *time.Time) string {
		if t == nil {
			return "—"
		}
		return t.UTC().Format("2006-01-02 15:04Z")
	},
	"neg":   func(n int64) bool { return n < 0 },
	"upper": strings.ToUpper,
	"pct":   func(n int) string { return itoa(n) + "%" },
	"cost":  func(k ledger.Kind) bool { return k == ledger.KindCost },
}

var pages = map[string]*template.Template{}

func init() {
	for _, name := range []string{"auth", "org", "agent", "members", "billing", "public", "landing"} {
		pages[name] = template.Must(template.New("layout.html").Funcs(funcs).
			ParseFS(templateFS, "templates/layout.html", "templates/"+name+".html"))
	}
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	var buf bytes.Buffer
	if err := pages[name].Execute(&buf, data); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleCSS(w http.ResponseWriter, r *http.Request) {
	b, _ := templateFS.ReadFile("templates/app.css")
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(b)
}

type landingPage struct{ BaseURL string }

func (s *Server) handleLanding(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "landing", landingPage{BaseURL: strings.TrimRight(s.cfg.BaseURL.String(), "/")})
}
