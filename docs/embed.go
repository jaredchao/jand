// Package docs embeds the agent guide so that jand guide can print it.
package docs

import _ "embed"

// Agent is docs/AGENT.md: the operating contract for agents using jand, as a
// template with __JAND__ and __RELAY_URL__ placeholders and mode sections.
//
//go:embed AGENT.md
var Agent string

// Template is docs/jand-template.md: the structure of a handoff packet.
//
//go:embed jand-template.md
var Template string

// AgentEN is the English operating guide with the same topic and mode markers.
//
//go:embed AGENT.en.md
var AgentEN string

// TemplateEN is the English handoff template.
//
//go:embed jand-template.en.md
var TemplateEN string
