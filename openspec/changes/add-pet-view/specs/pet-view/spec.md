# Spec Delta

## Purpose

Shows every session as a generated pet that reacts to its session's activity, so users can see at a glance what all their Claude sessions are doing, in a way that is fun to watch.

## ADDED Requirements

### Requirement: Pet view placement
The web UI SHALL offer the pet view as a `#/pets` route and as a "cards | pets" toggle on the dashboard. The dashboard MUST default to cards, and the toggle choice MUST be remembered per browser.

#### Scenario: Route
- **WHEN** the user opens `#/pets`
- **THEN** the page shows one pet per live session across all hosts

#### Scenario: Toggle remembered
- **WHEN** the user picks "pets" on the dashboard and reloads the page
- **THEN** the dashboard shows pets

### Requirement: Deterministic pets
A session's pet (body, eyes, ears, pattern, accessory, name) SHALL be a pure function of the session id, and its colour a pure function of the host name using the theme's host colours.

#### Scenario: Reload
- **WHEN** the same session is shown before and after a page reload
- **THEN** its pet's drawing and name are identical

#### Scenario: Same host, same family
- **WHEN** two sessions run on the same host
- **THEN** their pets have the same colour

### Requirement: Pets show their state
Each pet SHALL show its session's pet state (see `session-activity`) by its drawing and a text label, including the tool kind (read, edit, run, web) for `tool`.

#### Scenario: Waiting
- **WHEN** a session's pet state becomes `waiting`
- **THEN** its pet shows the waiting look and the label "waiting"

#### Scenario: No hooks installed
- **WHEN** no hook has been received for a live session
- **THEN** its pet is shown awake and idle, with a one-time hint that installing hooks adds more life

### Requirement: Pets arrive and leave
A pet SHALL appear when its session appears and play a leaving animation, then disappear, when its session exits or is gone.

#### Scenario: Session exits
- **WHEN** a session's state becomes `leaving`
- **THEN** its pet fades out and is removed from the view and the list

### Requirement: Bubbles
A pet SHALL show the activity text in a speech bubble: at most one new bubble per pet per 900 ms, a new bubble replacing the old one. Bubble text MUST be rendered as plain text, never as HTML.

#### Scenario: HTML in text
- **WHEN** activity text contains `<img src=x onerror=alert(1)>`
- **THEN** the bubble shows those characters literally and no element is created

#### Scenario: Burst
- **WHEN** three text activities for one pet arrive within 900 ms
- **THEN** only one bubble is shown for that interval

### Requirement: Sub-pets
Each tracked sub-agent SHALL appear as a small sub-pet near its parent, coloured from the parent, with a reduced state set (idle, working, hurt, leaving). At most 6 sub-pets per pet and 150 in the view SHALL be drawn; extras MUST be shown as a `+N` badge on the parent.

#### Scenario: Sub-agent starts
- **WHEN** a sub-agent is added to a session
- **THEN** a sub-pet appears next to that session's pet

#### Scenario: Over the cap
- **WHEN** a session has 8 sub-agents
- **THEN** 6 sub-pets are drawn and the parent shows `+2`

### Requirement: Click to attach
Activating a pet (click, or Enter when focused) SHALL open that session's terminal view at `#/s/<host>/<id>`.

#### Scenario: Click
- **WHEN** the user clicks the pet of session `abc` on host `box`
- **THEN** the location becomes `#/s/box/abc`

### Requirement: Accessible list
The pet view SHALL always include a list of the same sessions (name, host and id, state, sub-agent count) that assistive technology can read, and pets MUST be keyboard focusable.

#### Scenario: Screen reader
- **WHEN** a screen reader reads the pet view
- **THEN** it can read each session's name, host, state and sub-agent count

### Requirement: Motion
Pets SHALL wander while there are at most 60 pets and sit in a grid above that. With `prefers-reduced-motion: reduce`, pets MUST NOT wander or animate; state stays visible from the drawing and label.

#### Scenario: Reduced motion
- **WHEN** the browser prefers reduced motion
- **THEN** pets are static and still show their state

#### Scenario: Many pets
- **WHEN** 61 sessions are live
- **THEN** pets are laid out in a grid and do not wander

### Requirement: Themed
The pet view SHALL take its colours from the active theme's tokens, so every theme renders it without extra code.

#### Scenario: Theme switch
- **WHEN** the user switches from a dark to a light theme
- **THEN** stage, bubbles and labels use the new theme's colours
