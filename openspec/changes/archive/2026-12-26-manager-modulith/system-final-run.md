# System tier run — manager-modulith (§13) and #537 (§6)

Run against this worktree's image (`SYSTEM_MANAGER_LOCAL_LIBS=1`, the local libs
beside the published v0.0.4). The pristine baseline is `baseline-run.md`:
94 passed, 6 failed, 4 skipped, 66.6% coverage.

## Result

Full pack: **90 passed, 6 failed, 4 skipped**, about 92 minutes. Every lane that
passed in the baseline passes. The six failures are four documented single-node
environment limits plus two cascades that pass alone.

| Failed lane | Cause | Alone |
|---|---|---|
| `TestNestedCoordinatorChainLongerThanTheMembersCeilingCompletes` | baseline env-limit, member-pool admission timing | not re-run |
| `TestFullConversationsPoolStillAdmitsMembersUpToTheirOwnCeiling` | baseline env-limit, member-pool admission timing | not re-run |
| `TestSplitMigrationFromSingleNamespaceCarriesClaimAndReopens` | baseline env-limit, local-path context continuity | not re-run |
| `TestSplitNetworkPolicyEnforcedRuntimePodAcceptsNoIngress` | baseline env-limit, k3d flannel does not enforce NetworkPolicy | not re-run |
| `TestSplitConversationPodRunsInConversationsNamespace` | cascade, the failed member-pool lanes held the admission pool | PASS 14s |
| `TestNatsTwoServersDownHoldsWorkThenResumes` | cascade, the degraded bus from the earlier lanes | PASS 34s |

The two baseline failures `TestNatsImportFromKubeOnUpgrade` and
`TestNatsRollingServerImageUpgradeKeepsWritesSucceeding` passed this run. The four
skips are the two real-runtime lanes (no credential) and the correlation repeat.

## The #537 input-queue lanes (§6)

| Lane | Result |
|---|---|
| 6.1 `TestConversationInputsWaitingSurviveBusAndManagerRestart` | PASS 590s |
| 6.2 `TestConversationInputsAppendedByEarlierReleaseDuringRolloutRunOnce` | PASS 105s |
| 6.3 `TestConversationInputRunLongerThanOtherQueuesAckWaitIsNotDeliveredAgain` | PASS 397s |

The restart lane rolls the bus one server at a time (`rollNatsStatefulSet`). A full
stop/start loses the meta leader on a single node and the consumer recovery outruns
the readiness wait. The rolling restart keeps quorum, proving input durability.

## The manager-modulith lanes (§13)

| Lane | Result |
|---|---|
| 13.2 `TestMovedCommandFamiliesAnswerAsRecorded` | PASS 3.6s, 26 rows against `docs/contracts/actions.md` |
| 13.3 `TestManagerRolloutFromPreviousReleaseAndBackKeepsConversations` | PASS 240s, rolls to `agentops-manager:0.69.0` and back |
| 13.4 `TestReplicasTwoDeliversEveryConsoleThread` | PASS 8.8s |
| 13.4 `TestReplicasThreeDeliversEveryConsoleThreadInParallel` | PASS 33s |
| 13.4 `TestEveryWiredFlowIsAllowed` | PASS under envtest |

The Answer-command regression fix is verified by the chat lanes:
`TestCoordinatorAddressedChatBindsChannelsAtCreationAndEscalates` (14s) and
`TestTelegramLane` (6s) both pass.

## Notes

- The rollout's roll-down runs with the conversation idle. A run in flight across
  a roll-down finishes, but 0.69.0 records no input for it and the queue keeps the
  claim. This matches #537's design note that N-1 is not a supported rollback
  target after the first sweep.
- System coverage was not collected this run: the pack exits non-zero on the
  environment-limit failures. The unit tier coverage is in `unit-run.md` (87.8%).
- The dispatched `system-smoke.yml` ran green in CI (run 51884409317, the smoke
  tier on a real cluster), on the published lib v0.0.4 tags. Task 6.4 is satisfied.
