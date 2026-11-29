# Specification Quality Checklist: Application Self-Update

**Purpose**: Validate specification completeness and quality before proceeding to planning
**Created**: 2026-11-28
**Feature**: [spec.md](../spec.md)

## Content Quality

- [x] No implementation details (languages, frameworks, APIs)
- [x] Focused on user value and business needs
- [x] Written for non-technical stakeholders
- [x] All mandatory sections completed

## Requirement Completeness

- [x] No [NEEDS CLARIFICATION] markers remain
- [x] Requirements are testable and unambiguous
- [x] Success criteria are measurable
- [x] Success criteria are technology-agnostic (no implementation details)
- [x] All acceptance scenarios are defined
- [x] Edge cases are identified
- [x] Scope is clearly bounded
- [x] Dependencies and assumptions identified

## Feature Readiness

- [x] All functional requirements have clear acceptance criteria
- [x] User scenarios cover primary flows
- [x] Feature meets measurable outcomes defined in Success Criteria
- [x] No implementation details leak into specification

## Notes

- Iteration 1: one `[NEEDS CLARIFICATION]` marker (FR-001, check policy). Resolved in the 2026-11-28 session: automatic check on by default, GM switch to turn it off, manual check always available (FR-001 to FR-003).
- Iteration 1: FR-024 said "within a bounded time", which is not testable. Replaced with 60 seconds.
- The requirements and success criteria are technology-agnostic. The Data & Persistence Impact, UI Impact, and Constitution Check sections name layers, Fyne, and the sqlc/dbgen/docs workflow because the constitution and `CLAUDE.md` require it ("Persistence specs must name migration, sqlc, dbgen, and docs impact"; "UI specs must name affected Fyne screens/dialogs"). The Assumptions section names GitHub Releases and the current release file names as an external dependency. This is not a design choice.
- Planning must amend constitution Principle VI with a named exception for spec 005 (outbound access to the public release service). The 004 exception forbids internet access today.
- Inherited from fallout-terminal BUG-001: FR-034 and SC-015 require each release to be checked against the oldest published self-updating version.
- 2026-11-28 `/speckit-analyze` remediation: FR-016 (state order), FR-022 (one complete copy), FR-030 (download hosts), Data & Persistence Impact, and Constitution Check now record the plan's decisions. All items still pass.
- 2026-11-28 second `/speckit-analyze` remediation: the trial launch no longer applies the interrupted-protocol rules to its own record, the success notice appears in the first session, and record reads and writes retry on Windows. Only the plan artifacts changed; the spec needed no edit. All items still pass.
- 2026-11-28 third `/speckit-analyze` remediation: a failed `applied` write ends without rollback, the subcommands never touch the recovery record, and permission failures in tests are injected so the same tests run on Windows. Only the plan artifacts changed. All items still pass.
- 2026-11-28 fourth `/speckit-analyze` remediation: the rollback deletes the new version's journal files before restoring the data, an interrupted rollback is recorded as `rolling-back` and reported as `recovery`, a version installed by hand clears the record silently, and the Windows CI job runs real processes from the executable and from `<exe>.old`. Only the plan artifacts changed. All items still pass.
- 2026-11-28 fifth `/speckit-analyze` remediation: files that a running process holds are renamed to `<exe>.stale-*` instead of deleted, both for a leftover `<exe>.old` and for the new file during a rollback, and startup cleanup removes them. The data copy drops stale journal files of an earlier copy. The fixture builder moved to a shared `main_test.go`. Only the plan artifacts changed. All items still pass.
- 2026-11-28 sixth `/speckit-analyze` remediation: after a failed or interrupted rollback, only the files that the manual restore needs are kept, and the usual startup cleanup still runs. The plan lists the `<exe>.stale-*` files. Only the plan artifacts changed. All items still pass.
