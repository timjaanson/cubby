// Package web holds browser-side assets that the server embeds and serves.
package web

import _ "embed"

//go:embed kv.js
var KVJS []byte

//go:embed share.js
var ShareJS []byte

//go:embed ui.js
var UIJS []byte
