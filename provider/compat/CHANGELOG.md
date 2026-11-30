# Changelog

Notable changes to package `compat`.

The format is based on [Keep a Changelog](https://keepachangelog.com/).

## [Unreleased]

### Added

- `reasoning_effort=none` when `Options.ThinkingBudget == 0` (Ollama thinking models)
- `options.num_ctx` when `Options.ContextWindow > 0` (Ollama / OpenAI-compat context size)

### Fixed

- Tool-call deltas flushed on any terminal `finish_reason` (not only `tool_calls`)
- Request `ToolChoice` forwarded to the upstream API
