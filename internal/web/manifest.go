package web

import (
	"encoding/json"
	"fmt"
)

// App colours, used for the manifest and the page's theme-color tags. They are the
// background colours of assets/static/app.css (light and dark scheme); the icons
// (assets/icons_test.go) use the dark one. Keep the three in step.
const (
	colorLight = "#fafafa"
	colorDark  = "#111111"
)

// appName is DRADIS's name on a home screen.
const appName = "DRADIS"

type webManifest struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	ShortName       string         `json:"short_name"`
	StartURL        string         `json:"start_url"`
	Scope           string         `json:"scope"`
	Display         string         `json:"display"`
	BackgroundColor string         `json:"background_color"`
	ThemeColor      string         `json:"theme_color"`
	Icons           []manifestIcon `json:"icons"`
}

type manifestIcon struct {
	Src   string `json:"src"`
	Sizes string `json:"sizes"`
	Type  string `json:"type"`
}

// buildManifest returns the web app manifest that makes DRADIS installable as a home-screen
// app. id, start_url and scope are all the base path plus "/", the URL the service worker
// controls; the id keeps the app's identity stable if start_url ever changes. It is the same
// for every user (browsers fetch it without cookies) and is built once at startup.
func buildManifest(basePath string, static *staticFiles) ([]byte, error) {
	home := basePath + "/"
	m := webManifest{
		ID:              home,
		Name:            appName,
		ShortName:       appName,
		StartURL:        home,
		Scope:           home,
		Display:         "standalone",
		BackgroundColor: colorDark,
		ThemeColor:      colorDark,
	}
	// The icons with their pixel sizes. apple-touch-icon (icon-180) is linked from the page
	// instead, as iOS reads it from there.
	icons := []struct {
		name string
		size int
	}{
		{"icons/icon-192.png", 192},
		{"icons/icon-512.png", 512},
	}
	for _, icon := range icons {
		src, err := static.url(basePath, icon.name)
		if err != nil {
			return nil, fmt.Errorf("manifest icon: %w", err)
		}
		m.Icons = append(m.Icons, manifestIcon{
			Src:   src,
			Sizes: fmt.Sprintf("%dx%d", icon.size, icon.size),
			Type:  "image/png",
		})
	}
	return json.Marshal(m)
}
