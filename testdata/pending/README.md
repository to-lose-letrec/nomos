# Pending fixtures

Fixtures for defect classes nomos does not detect. They are kept outside the
active `testdata/` directory so the test suite does not imply coverage that is
not there.

## vacuous-tautology.md

A vacuous requirement: "may schedule X" and "may also defer X" under the same
condition, with nothing further constraining either. The constraint language
can express both permissions, but nomos has no vacuity check. The `vacuous`
finding kind is reserved and never emitted. If a vacuity classifier is added,
this fixture moves back into `testdata/`.
