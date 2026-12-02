package webui

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestValidateBuild(t *testing.T) {
	valid := fstest.MapFS{
		"index.html": {Data: []byte(`<!doctype html><html><head>
			<link rel="stylesheet" href="/assets/index.css?v=1">
			<link rel="preconnect" href="https://fonts.example/css">
		</head><body>
			<!-- <script src="/assets/commented-out.js"></script> -->
			<script type="module" crossorigin src="/assets/app%20main.js"></script>
		</body></html>`)},
		"assets/index.css":    {Data: []byte("body{}")},
		"assets/app main.js":  {Data: []byte("console.log(1)")},
	}
	if err := ValidateBuild(valid); err != nil {
		t.Fatalf("expected valid build, got %v", err)
	}

	if err := ValidateBuild(nil); err == nil {
		t.Fatal("expected error for nil fs")
	}

	if err := ValidateBuild(fstest.MapFS{}); err == nil || !strings.Contains(err.Error(), "index.html") {
		t.Fatalf("expected missing index.html error, got %v", err)
	}

	missingAsset := fstest.MapFS{
		"index.html": {Data: []byte(`<script type="module" src="/assets/missing.js"></script>`)},
	}
	if err := ValidateBuild(missingAsset); err == nil || !strings.Contains(err.Error(), "/assets/missing.js") {
		t.Fatalf("expected missing asset error, got %v", err)
	}

	traversal := fstest.MapFS{
		"index.html": {Data: []byte(`<script src="/assets/../../secret.js"></script>`)},
	}
	if err := ValidateBuild(traversal); err == nil {
		t.Fatal("expected traversal path error")
	}

	dirRef := fstest.MapFS{
		"index.html": {Data: []byte(`<link rel="stylesheet" href="/assets">`)},
		"assets/a":   {Data: []byte("x")},
	}
	if err := ValidateBuild(dirRef); err == nil {
		t.Fatal("expected error when asset reference points to directory")
	}
}
