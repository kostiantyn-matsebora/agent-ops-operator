## ADDED Requirements

### Requirement: Every pull request checks the manager's structure

CI SHALL check the manager's structure on a pull request that touches the manager, and each check SHALL report through the always-present check:

- the import check, against the manager's table of modules and layers
- the size limits on functions and non-test files
- the Go linter, which is the existing per-module Go gate

The import check and the size limits are new. The Go gate already judges the lines a change adds, and this change adds no new linter job.

Wiring the layering job and the size job into the always-present check (`ci-green`) is in scope. The Go gate keeps its own existing job.

Each check SHALL print the file, the line and the rule it failed, and never a suppressed or summarised count alone.

A pull request that touches nothing under the manager and nothing the checks read SHALL skip them, and the always-present check SHALL still pass.

#### Scenario: A forbidden import is added

- **WHEN** a pull request adds an import from one module's handler package to another module's store package
- **THEN** the import check fails, the always-present check fails, and the output names the file, the line and the rule

#### Scenario: A function or file exceeds its size limit

- **WHEN** a pull request makes a function or a non-test file of the manager longer than its limit
- **THEN** the size check fails, the always-present check fails, and the output names the function or file and the rule

#### Scenario: The linter reports

- **WHEN** the Go linter reports a finding in the manager
- **THEN** the lint job fails and the always-present check fails

#### Scenario: A pull request that does not touch the manager

- **WHEN** a pull request changes only documentation
- **THEN** the three checks are skipped and the always-present check passes

#### Scenario: The check script itself changes

- **WHEN** a pull request changes the import check or the table it reads
- **THEN** the check's own tests run, and the check runs against the manager
