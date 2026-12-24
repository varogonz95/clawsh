# Spec Delta

## Purpose

Gives browser tabs of `clawsh web` one activity stream covering every configured host, so the pet view never talks to agents directly.

## ADDED Requirements

### Requirement: Merged activity stream
`clawsh web` SHALL serve `GET /api/activity` as server-sent events behind its access key. The first event MUST be a snapshot of the pet state of every live session on every reachable host; later events MUST be the hosts' activity events, each tagged with its host name.

#### Scenario: Two hosts
- **WHEN** a tab connects while hosts `a` and `b` each run one session
- **THEN** the first event lists both sessions, tagged `a` and `b`

#### Scenario: Live event
- **WHEN** a `PreToolUse` hook reaches host `a`'s agent after the tab connected
- **THEN** the tab receives a `tool` activity tagged with host `a`

#### Scenario: Missing access key
- **WHEN** a request to `/api/activity` has no valid access key
- **THEN** `clawsh web` refuses it as for other `/api` endpoints

### Requirement: Host failures do not break the stream
An unreachable host or an agent without `/v1/activity` SHALL be left out of the stream, retried in the background, and MUST NOT close the stream for other hosts.

#### Scenario: Old agent
- **WHEN** host `b` runs an agent that answers 404 for `/v1/activity`
- **THEN** the tab still receives host `a`'s events and no error closes the stream

#### Scenario: Host comes back
- **WHEN** host `b` becomes reachable while a tab is connected
- **THEN** the tab receives a snapshot of host `b`'s sessions, then its events

### Requirement: Slow tabs are dropped
A tab that cannot keep up SHALL be disconnected; other tabs and the upstream agent streams MUST be unaffected. A reconnecting tab MUST start from a fresh snapshot.

#### Scenario: Stalled tab
- **WHEN** one of two tabs stops reading
- **THEN** that tab's stream is closed and the other keeps receiving events

### Requirement: Upstream streams only while watched
`clawsh web` SHALL hold agent activity streams open only while at least one tab is subscribed to `/api/activity`.

#### Scenario: Last tab leaves
- **WHEN** the last subscribed tab disconnects
- **THEN** `clawsh web` closes its agent activity streams
