package web

import (
	"embed"
	"net/http"
)

//go:embed index.html assets/*
var files embed.FS

func Register(mux *http.ServeMux) {
	static := http.FileServerFS(files)
	mux.Handle("GET /{$}", static)
	mux.Handle("GET /assets/", static)
}
