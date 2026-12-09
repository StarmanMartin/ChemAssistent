package ui

// css is app.py's CSS verbatim (the window is transparent around the rounded prompt box).
const css = `/* The window is transparent around the rounded prompt box. */
.popup-window {
    background-color: transparent;
}
.prompt-box {
    background: rgba(35, 35, 35, 0.98);
    border: 1px solid rgba(255, 255, 255, 0.18);
    border-radius: 12px;
    padding: 12px;
}
.prompt-box entry {
    font-size: 15px;
    min-height: 36px;
}
.prompt-heading, .assistant-title {
    color: #ffffff;
    font-weight: bold;
    font-size: 15px;
}
.prompt-hint, .dim {
    color: #a8adb3;
    font-size: 11px;
}
.prompt-error, .request-error {
    color: #ffb4b4;
}
.assistant-main {
    background: #1e1f22;
}
.assistant-header {
    background: #26282c;
    border-bottom: 1px solid rgba(255, 255, 255, 0.08);
    padding: 4px 8px;
}
.results-heading {
    color: #ffffff;
    font-weight: bold;
    font-size: 14px;
}
.tab-state.waiting {
    color: #d6da1e;
}
.tab-state.running {
    color: #ffffff;
}
.tab-state.done {
    color: #2a9fd8;
}
.tab-state.failed {
    color: #c0505a;
}
.tab-state.rejected, .tab-state.abandoned {
    color: #a8adb3;
}
.inline-card {
    margin: 2px 0;
}
.subagent-block {
    margin: 4px 0;
    padding: 6px 0 6px 10px;
    border-left: 2px solid rgba(255, 255, 255, 0.18);
}
.subagent-block.running {
    border-left-color: #2a9fd8;
}
.subagent-block.failed {
    border-left-color: #c0505a;
}
.subagent-name {
    color: #ffffff;
    font-weight: bold;
}
.inline-result {
    border-top: 1px solid rgba(255, 255, 255, 0.10);
    padding-top: 8px;
}
.request-card.rejected, .request-card.abandoned {
    border-color: rgba(255, 255, 255, 0.25);
}
.conversation-tabs tab {
    padding: 2px 4px;
}
.tab-badge {
    color: #d6da1e;
    font-weight: bold;
    font-size: 11px;
}
.links-popover {
    padding: 8px;
}
.request-card {
    background: #2a2c30;
    border: 1px solid rgba(255, 255, 255, 0.10);
    border-radius: 10px;
    padding: 10px;
}
.request-card.waiting {
    border-color: #d6da1e;
}
.request-card.failed {
    border-color: #c0505a;
}
.request-card.done {
    border-color: #2a9fd8;
}
.request-target {
    color: #f0b35a;
    font-size: 11px;
    font-weight: bold;
}
.request-target.request-destructive {
    color: #ff7b72;
}
.request-card.waiting.destructive {
    border-color: #c0505a;
}
.request-purpose {
    color: #ffffff;
    font-weight: bold;
}
.request-code, .request-output {
    font-family: monospace;
    font-size: 11px;
}
.request-status {
    color: #d0d4d8;
    font-size: 11px;
}
.chat-user {
    background: #2f4f63;
    color: #ffffff;
    border-radius: 10px;
    padding: 8px 12px;
}
.chat-assistant {
    color: #e6e6e6;
}
.attachment-chip {
    background: #2a2c30;
    border: 1px solid rgba(255, 255, 255, 0.15);
    border-radius: 12px;
    padding: 0 0 0 8px;
}
.recent-list, .recent-list row {
    background: transparent;
}
.recent-list row {
    border-radius: 6px;
    padding: 2px 6px;
}
.recent-list row:hover, .recent-list row:selected {
    background: rgba(255, 255, 255, 0.08);
}
.recent-title {
    color: #e6e6e6;
}
.chat-input text {
    background: #2a2c30;
    color: #ffffff;
}
`
