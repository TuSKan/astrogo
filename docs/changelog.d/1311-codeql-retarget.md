---
type: Fixed
pr: 1311
---
**A stacked pull request can be merged once its parent has.** GitHub moves it onto `main` without a push, so CodeQL, which the branch ruleset requires, never ran on it and its merge stayed blocked. CodeQL now also runs when a pull request's base changes to `main`.
