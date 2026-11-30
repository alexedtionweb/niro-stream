# Changelog

Notable changes to package `tools`.

The format is based on [Keep a Changelog](https://keepachangelog.com/).

## [Unreleased]

### Added

- `ExtractTextToolCalls` / `StripTextToolCalls` — recover fenced/raw JSON and call-expression prose (`agent_foo(k="v")`)
- ToolLoop holds pseudo-JSON text until recovery succeeds, then emits real tool-call frames
- `MaxToolResultChars` / `MaxContextChars` — truncate tool payloads and fit message history under a soft context budget
- `ContextInputChars` — conservative message-history char budget from context_window (does not truncate SystemPrompt)

### Changed

- `ToolChoiceRequired` / `function:…` still force a text synthesis round after the first tool batch; `auto` may use multiple tool rounds until the penultimate MaxRounds slot
- Last round always forces `ToolChoiceNone`
- Tool executors that implement `Names() []string` enable text tool-call recovery automatically
