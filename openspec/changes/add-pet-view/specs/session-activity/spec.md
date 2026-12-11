# Spec Delta

## Purpose

Lets viewers see what each managed session, and each sub-agent inside it, is doing right now, derived from Claude Code hook events, without exposing more than the web UI already can.

## ADDED Requirements

### Requirement: Hook events carry activity fields
`POST /v1/hooks` SHALL accept the optional fields `agent_id`, `agent_type`, `tool_name`, `tool_arg`, `last_assistant_message`, `delta` and `notification_type`, and `clawsh hook` SHALL fill them from Claude Code's hook input. A body without them MUST be handled as before.

#### Scenario: Old hook body still applies
- **WHEN** a hook posts `{"event":"Stop","clawsh_session_id":"<id>"}` with no new fields
- **THEN** the agent answers 204 and the session status becomes `idle`, as today

#### Scenario: New fields forwarded
- **WHEN** Claude Code runs `clawsh hook PreToolUse` with `tool_name` `Bash` and `agent_id` `a1` on stdin
- **THEN** the posted body carries `tool_name: "Bash"` and `agent_id: "a1"`

### Requirement: Pet state per session
The agent SHALL keep a current pet state for each managed session, one of `sleeping`, `idle`, `thinking`, `talking`, `tool`, `waiting`, `happy`, `hurt`, `leaving`, set by the latest relevant hook event as in the state table of `design.md`. `tool` states MUST name the tool.

#### Scenario: Prompt submitted
- **WHEN** a `UserPromptSubmit` hook arrives for a session
- **THEN** its pet state is `thinking`

#### Scenario: Tool in use
- **WHEN** a `PreToolUse` hook with `tool_name` `Edit` arrives
- **THEN** the pet state is `tool` with tool `Edit`

#### Scenario: Tool ends
- **WHEN** a `PostToolUse` hook arrives after a `PreToolUse`
- **THEN** the pet state leaves `tool` and returns to `thinking`

#### Scenario: Turn finished
- **WHEN** a `Stop` hook arrives
- **THEN** the pet state is `happy`, then `idle` about 4 seconds later

#### Scenario: Failure
- **WHEN** a `StopFailure` or `PostToolUseFailure` hook arrives
- **THEN** the pet state is `hurt` for about 3 seconds, then the state it had before

#### Scenario: Needs input
- **WHEN** a `Notification` hook arrives
- **THEN** the pet state is `waiting` until the next state-changing hook

#### Scenario: Session ends
- **WHEN** the session's process exits or a `SessionEnd` hook arrives
- **THEN** the pet state is `leaving`

#### Scenario: No hooks seen
- **WHEN** a live session has received no hook
- **THEN** its pet state is `idle` and stays so until a hook arrives or the session exits

### Requirement: Stale states decay
A pet state SHALL NOT stay busy forever when hooks stop arriving: a `tool` state older than 60 seconds MUST decay to `thinking`, and a session with no hook for 10 minutes MUST become `sleeping`.

#### Scenario: Lost PostToolUse
- **WHEN** a `PreToolUse` arrives and no further hook arrives for 60 seconds
- **THEN** the pet state is `thinking`

#### Scenario: Long silence
- **WHEN** no hook arrives for a live session for 10 minutes
- **THEN** its pet state is `sleeping`

### Requirement: Sub-agents tracked per session
The agent SHALL track sub-agents by `agent_id`: added on `SubagentStart` or on the first hook carrying an unknown `agent_id`, removed on `SubagentStop` and when the parent session leaves. A session MUST hold at most 6 sub-agents; when full, the oldest idle one is dropped and the extra count reported.

#### Scenario: Sub-agent starts and stops
- **WHEN** `SubagentStart` with `agent_id` `a1` arrives, then `SubagentStop` with `a1`
- **THEN** the session's snapshot lists `a1` after the first and not after the second

#### Scenario: Missed start
- **WHEN** a `PreToolUse` with unknown `agent_id` `a2` arrives
- **THEN** `a2` is added to the session's sub-agents

#### Scenario: Cap reached
- **WHEN** a seventh sub-agent starts while six are tracked
- **THEN** the session lists six sub-agents and reports one extra

### Requirement: Activity stream endpoint
The agent SHALL serve `GET /v1/activity` as server-sent events behind the bearer token. The first event MUST be a snapshot of every live session's pet state; later events MUST be activity events. A subscriber that cannot keep up MUST be disconnected, never block hook handling.

#### Scenario: Late subscriber
- **WHEN** a client connects after a `UserPromptSubmit` for session S
- **THEN** the first event is a snapshot in which S is `thinking`

#### Scenario: Unauthenticated
- **WHEN** a client connects without a valid token
- **THEN** the agent answers 401

#### Scenario: Slow subscriber
- **WHEN** a subscriber stops reading while hooks keep arriving
- **THEN** the agent closes that subscriber's stream and hooks keep answering promptly

### Requirement: Text deltas are coalesced
The agent SHALL emit at most one `text` activity per session every 250 milliseconds, carrying the latest accumulated text.

#### Scenario: Fast stream
- **WHEN** ten `MessageDisplay` hooks arrive for one session within 100 milliseconds
- **THEN** subscribers receive at most one `text` activity for that interval

### Requirement: Text is reduced before it leaves the machine
`clawsh hook` MUST NOT post Claude Code's raw tool input; it SHALL send only `tool_arg`, a file basename or a command's first word. Every text the agent emits MUST be at most 80 characters. No activity or pet state SHALL be written to disk.

#### Scenario: Long message
- **WHEN** a `Stop` hook carries a 500-character `last_assistant_message`
- **THEN** the emitted text is at most 80 characters and ends with an ellipsis

#### Scenario: Secret in a command
- **WHEN** a `PreToolUse` for `Bash` carries `curl -H "Authorization: Bearer s3cret" …`
- **THEN** neither the posted hook body nor any emitted event contains `s3cret`; the tool text is `curl`

### Requirement: Bubble text can be turned off
With `clawsh agent --no-bubbles`, the agent SHALL emit states, tool names and sub-agents but no assistant or notification text.

#### Scenario: Bubbles off
- **WHEN** the agent runs with `--no-bubbles` and a `Stop` hook carries a message
- **THEN** the `done` activity and the snapshot carry no text

### Requirement: Unknown sessions are ignored
Hook events that match no managed session SHALL produce no activity, as for status today.

#### Scenario: Unknown session id
- **WHEN** a hook posts an unknown `clawsh_session_id`
- **THEN** the agent answers 202 and subscribers receive nothing
