// Package assets installs the default configuration and serves the status UI
package assets

import (
	"io/fs"
	"os"
	"path/filepath"
)

const (
	bundledWebDir = "web/dist"
	webRuntimeDir = "static"
)

type statusFiles struct {
	fallback fs.FS
	legacy   bool
}

// Operators may keep a notice in web/motd.html. Expose
// just that one file, even when the working directory is a source checkout.
func (s statusFiles) Open(name string) (fs.File, error) {
	if s.legacy && name == "motd.html" {
		f, err := os.OpenInRoot("web", name)
		if !os.IsNotExist(err) {
			return f, err
		}
	}
	if s.fallback != nil {
		return s.fallback.Open(name)
	}
	local, err := filepath.Localize(name)
	if err != nil {
		// The static handler probes "" for / and tries index.html on fs.ErrInvalid
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return os.OpenInRoot(webRuntimeDir, local)
}

// Dashboard serves operator customisations from static/ if present, falling
// back to the embedded bundle when the directory does not exist. Files
// reached via symlinks must stay within the selected directory.
func Dashboard(src fs.FS, legacy bool) (fs.FS, error) {
	bundle, err := fs.Sub(src, bundledWebDir)
	if err != nil {
		return nil, err
	}
	files := statusFiles{fallback: bundle, legacy: legacy}
	if st, err := os.Stat(webRuntimeDir); err == nil && st.IsDir() {
		files.fallback = nil
	}
	return files, nil
}

// Install creates missing config/UI files in the working directory.
// It returns the first write failure before any network service starts.
func Install(src fs.FS) error {
	if _, err := os.Stat("config.yaml"); os.IsNotExist(err) {
		defaultConfig, err := fs.ReadFile(src, "config.yaml")
		if err != nil {
			return err
		}
		if err = os.WriteFile("config.yaml", defaultConfig, 0600); err != nil {
			return err
		}
	}

	// Release the web bundle to disk if the runtime dir does not exist yet.
	if _, err := os.Stat(webRuntimeDir); os.IsNotExist(err) {
		bundle, err := fs.Sub(src, bundledWebDir)
		if err != nil {
			return err
		}
		if err = releaseWeb(bundle); err != nil {
			return err
		}
	}
	return nil
}

// releaseWeb copies the embedded web bundle into webRuntimeDir.
func releaseWeb(src fs.FS) error {
	return fs.WalkDir(src, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(webRuntimeDir, filepath.FromSlash(path))
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		data, err := fs.ReadFile(src, path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0644)
	})
}
