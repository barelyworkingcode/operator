// Package image carries the files the box images are built from and the scripts run in them.
package image

import _ "embed"

// BrowserCheck launches WebKit in a browser box and prints the title and user agent of a page.
//
//go:embed browsercheck.js
var BrowserCheck string
