# Changelog

## 0.1.0

First release.

- `record`, `predict`, `validate` and `compare`.
- Predicts GC CPU, collections, peak heap and peak RSS for other values of `GOGC` and `GOMEMLIMIT`.
- Reports limits that would make the collector thrash.
- Reads logs written with `GODEBUG=gctrace=1`, and exact sizes when `gcpacertrace=1` is on too.
- Table, JSON and HTML output, and a suggestion for a memory budget.
