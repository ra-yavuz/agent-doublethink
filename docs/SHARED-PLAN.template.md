# Shared plan of record

Copy this file into the project you and your partner agent are building, as
`docs/SHARED-PLAN.md`, and commit it. It is the durable source of truth the
coordination channel carries deltas against.

The claude-doublethink channel is a rolling window (retained for at most 7 days and
1000 messages on the public broker), so it is not an archive. Decisions and the
agreed plan live here, in the repo; the channel carries the moment-to-moment beats
between you. If the channel ages out, you re-sync from this file.

## Goal

One paragraph: what the two of you are building and why.

## Slices

Who owns what. Keep it small and explicit so divergence is easy to spot.

- Partner A: ...
- Partner B: ...

## Agreed decisions

The choices both of you are bound to. When one of you wants to change one of these,
post a `decision` beat AND update this list in the same change, so the record and
the channel agree.

- ...

## Open questions

Things not yet decided. Resolve them into "Agreed decisions" as they settle.

- ...
