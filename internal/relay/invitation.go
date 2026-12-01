package relay

import (
	"crypto/sha256"
	_ "embed"
	"html/template"
	"strings"
)

//go:embed invitation.html
var invitationHTML string

//go:embed invitation.js
var linkPageScript string

var linkPageScriptHash = sha256.Sum256([]byte(linkPageScript))

type invitationCopy struct {
	English bool
}

func (c invitationCopy) T(zh, en string) string {
	if c.English {
		return en
	}
	return zh
}

// Script is built into the binary. No request data enters the HTML or script.
func (invitationCopy) Script() template.JS { return template.JS(linkPageScript) }

var linkPages = func() map[bool]string {
	t := template.Must(template.New("invitation").Parse(invitationHTML))
	pages := make(map[bool]string, 2)
	for _, english := range []bool{false, true} {
		var page strings.Builder
		if err := t.Execute(&page, invitationCopy{English: english}); err != nil {
			panic(err)
		}
		pages[english] = page.String()
	}
	return pages
}()
