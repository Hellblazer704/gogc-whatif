# Security

Please report vulnerabilities through GitHub's private reporting (Security tab,
"Report a vulnerability") rather than a public issue.

What the tool touches:

- `record` and `validate` run the command you give them, with your permissions
  and environment. `-load` is passed to `sh -c`. Do not build either from
  untrusted input.
- They add `GODEBUG=gctrace=1,gcpacertrace=1` to the program's environment and,
  for `validate`, `GOGC` and `GOMEMLIMIT`. Nothing else is changed.
- A recording holds heap sizes, timings and settings. The program's own output is
  passed through and not stored.
- `predict` and `compare` only read the files they are given. The tool never
  opens a network connection.
