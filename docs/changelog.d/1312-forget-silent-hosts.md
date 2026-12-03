---
type: Fixed
pr: 1312
---
**A `remote` test no longer fails at random.** A test server that never answered stayed remembered as silent after its test, and a later test whose server was given the same port had its requests refused unasked. The tests now forget silent hosts between tests.
