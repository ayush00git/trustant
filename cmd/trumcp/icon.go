package main

import (
	_ "embed"
	"encoding/base64"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// icon.png is main/web/trustant-logo-small.png (this module cannot embed
// ../../main): the icon agents show next to the server, e.g. Claude Desktop.
//
//go:embed icon.png
var iconPNG []byte

func serverIcons() []mcp.Icon {
	return []mcp.Icon{{
		Source:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(iconPNG),
		MIMEType: "image/png",
		Sizes:    []string{"50x50"},
	}}
}
