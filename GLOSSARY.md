# Release Verification glossary

| Term | Meaning |
| --- | --- |
| Journey | A customer-visible behavior spanning one or more project boundaries. |
| Assertion | An owner-approved, observable expectation for a journey. |
| Regression case | A versioned test, fixture, setup, reset and execution instructions for an assertion. |
| Attempt | One execution of a case with observed artifact identities, context and outcome. |
| Obligation | A required assertion for a particular release combination. |
| Advisory | The assessment of the obligations for one revision of a release target. |
| Consumer impact | The change in an observable outcome for the same consumer revision and assertion across two provider builds. |
| Staging capture | The request–response exchanges observed during one bounded, authorized scenario execution in staging. |
| Replay bundle | Sanitized provider exchanges, matching rules, version references and instructions for reproducing a specific live comparison through Microcks. |
| Benchmark episode | One enrolled provider PR build pair and its frozen consumer registration population, policy inputs and retained observations. |
| Paired control | A baseline and candidate execution for the same registered consumer assertion with equivalent starting conditions. |
| Full control | The paired controls for every eligible check in a benchmark episode. |
| PR lineage group | Episodes linked by a shared provider PR or known backport, revert or seeded-copy relationship. The group is assigned to one split. |
| Feature cutoff | The enrollment time of an episode. Only prior training and calibration controls completed strictly before this time can contribute history. |
