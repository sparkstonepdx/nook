package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/sparkstonepdx/nook/internal/names"
)

// readDocs writes the Markdown file a site's nook.json names as its docs, or nothing when it names none.
func readDocs(siteFolder string, out io.Writer) error {
	b, err := os.ReadFile(filepath.Join(siteFolder, "nook.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var manifest struct {
		Docs string `json:"docs"`
	}
	if err := json.Unmarshal(b, &manifest); err != nil || !names.DocsPath(manifest.Docs) {
		return nil // the deploy already said what's wrong with nook.json
	}
	f, err := os.Open(filepath.Join(siteFolder, filepath.FromSlash(manifest.Docs)))
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(out, f)
	return err
}
