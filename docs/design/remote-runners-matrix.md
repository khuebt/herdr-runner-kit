# Remote runners: behaviour matrix

Every behaviour of [remote runners](remote-runners.md), with the invariant it guards and the test that proves it. **Nothing here is shipped until its row says so.**

- **ID** is stable. A row is never renumbered; a behaviour that goes away becomes `retired`.
- **Status** is `planned`, `shipped` or `retired`. A row that spans two phases is `shipped` with its first test; what the later phase adds to that test is checked in that phase's review, not by a machine.
- **State** is the stub's status unless noted. "box" stands for the machine's name.
- **Invariant** names the rows of the [invariants table](remote-runners.md#11-invariants) that the row guards. `-` marks a rule of the command line, of a platform or of one gate that stands on its own, and a retired row.
- **Phase** is the [phase](remote-runners.md#141-phases) that ships the behaviour and its test. Two numbers mean that the later phase extends the test. A row that says "retired by" describes a temporary refusal.
- **Level**: `U` is a Go test with the injected exec function and two state folders; `U (macOS)` is one that exists on that OS only. `S` is a Go test against a real `sshd` with a built `hrk`, through the test's TCP proxy. `C` is the CI job that runs a v0.29.0 binary. `CI` is another named CI job. `M` is a step of a manual checklist on a real machine. `-` means that nothing proves the row yet, so it cannot be `shipped`.
- **Test** is the Go test that must exist and pass: a comma-separated list, each name in backquotes and unique under `internal/`, with a checklist or job after a semicolon. A row whose level is only `M`, `C` or `CI` names its checklist or job instead, and its status is set by hand in the pull request that ships it.

`TestDesignMatrixNamesExistingTests` in `internal/archtest` keeps the table true: a `shipped` row must name tests that exist, and a `planned` row whose tests all exist must be marked `shipped`. CI then runs the tests of the `shipped` rows and requires a pass for each, so a skipped test and a test that was not built both fail. Row IDs stay in this folder: they do not appear in code, test names or commit messages.

## Machines and switches

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| MC-1 | planned | no machine | `machine add box --ssh alias`, on a terminal | The resolved route is shown and confirmed; the record is written after one successful check; the hrk path is absolute | I17 | 3 | U | `TestMachineAddStoresCheckedRecord` |
| MC-2 | planned | box exists | `machine add box` | Refused; the record is unchanged | - | 3 | U | `TestMachineAddRefusesDuplicateName` |
| MC-3 | planned | any | a target that starts with `-`, a name or path outside the fixed character set, or the reserved name `off` | Refused before ssh runs | I17 | 3 | U | `TestMachineAddRefusesUnsafeValues` |
| MC-4 | planned | box exists | `machine check box`, all good | One line per item of the check answer | - | 3 | U | `TestMachineCheckReportsEachItem` |
| MC-5 | planned | hrk on box has no `__remote` | `machine check` | "hrk on box is too old", with the upgrade command; exit 1 | - | 3 | U | `TestMachineCheckNamesTooOldRemote` |
| MC-6 | planned | host key unknown or changed | any ssh call | Its own error naming the host key; never "unreachable"; nothing is sent | I8 | 3 | S | `TestSSHHostKeyFailureIsDistinct` |
| MC-7 | planned | box unreachable | `machine check` | Fails within the time limit; the ssh child is gone | I18 | 3 | S | `TestSSHDeadlineKillsChild` |
| MC-8 | planned | a link of box needs the puller, also one whose stub is terminal | `machine remove box` | Refused; the stubs and what each still needs are listed (covers CT-10) | I9, I20 | 6 | U | `TestMachineRemoveRefusesWhileWorkRemains` |
| MC-9 | planned | box never used | `machine remove box` | Record removed; no ssh | I11 | 3 | U | `TestMachineRemoveDeletesRecord` |
| MC-10 | planned | systemd on box, linger off | `machine check`; `spawn --machine` | Check names `loginctl enable-linger`; spawn is refused | I13 | 3, 7 | U, M | `TestCheckRequiresLingerOnSystemd`; gate step 3 |
| MC-11 | planned | clocks differ by over a minute | `machine check` | Warning with both times | - | 3 | U | `TestMachineCheckWarnsOnClockDifference` |
| MC-12 | planned | stdin is not a terminal | `machine add`; `machine adopt`; confirming a changed route; `machine repo --allow`; lifting a quarantine; `release` of a stub's result (its other paths are TR-10) | Refused; nothing written | I15, I19 | 3, 7, 9 | U | `TestLastingDecisionsNeedATerminal` |
| MC-13 | planned | box added | the ssh config now resolves to another host, user, port or proxy | Every ssh call is refused until the new route is confirmed | I8 | 3 | S | `TestChangedRouteIsRefusedUntilConfirmed` |
| MC-14 | planned | any | `machine off`, then `machine on` | Off: every entry point refuses, with no ssh process. On: they work again. The test grows with each phase that adds an entry point | I11 | 3, 6, 7 | U | `TestOffSwitchReachesEveryEntryPoint` |
| MC-15 | planned | before the soak week passed | `machine add` without `HRK_REMOTE_PREVIEW=1` | Refused. Retired by the closing pull request of phase 8, after the soak. | I11 | 3 | U | `TestMachineAddNeedsPreviewFlag` |
| MC-16 | planned | box has finished stubs only, and no link needs the puller (else MC-8) | `machine remove box` | A tombstone keeps the stubs as stubs; `doctor` is clean; the output lists what stays on box and on the main, with the commands that remove it. From phase 9 it also lists the results that nobody released: they stay in the quarantine repository, also when box was the last machine, and can still be read and released | I9, I19 | 6, 9 | U | `TestRemovedMachineLeavesTombstone` |
| MC-17 | planned | box has live stubs | `machine quarantine box` | The puller stops; every ssh call to box is refused; from phase 9, a result of its stubs that was not released cannot be released | I19 | 7, 9 | U | `TestQuarantineStopsContactAndHoldsChildren` |
| MC-18 | planned | state folder copied to another host | any remote command | Refused until `machine adopt` chooses "moved" or "new main" | I2 | 3 | U | `TestCopiedStateFolderIsRefused` |
| MC-19 | planned | login shell on box is not sh, bash or zsh; or `KillUserProcesses=yes` with herdr started from a session | `machine check`; `spawn --machine` | Check names it; spawn is refused | I13 | 3, 7 | U | `TestCheckRefusesUnsupportedSession` |
| MC-20 | planned | any | the `machine check` answer or an ssh error holds control characters or a token | Printed cleaned and redacted | I16 | 3 | U | `TestCheckOutputIsCleaned` |
| MC-21 | planned | box is quarantined | `machine quarantine box --off`, on a terminal | Contact resumes; the puller continues; no event lost or doubled | I3 | 7 | U | `TestLiftedQuarantineResumesWithoutLoss` |
| MC-22 | planned | box is off or quarantined, one of its stubs is live | the Stop hook's idle check | The main may report idle; one line says that news of box is paused | I20 | 6, 7 | U | `TestPausedMachineDoesNotKeepMainAwake` |
| MC-23 | planned | a puller is running | `machine off`, then `machine on` | Off: the puller stops contact within one loop. On: it continues; no event lost or doubled | I3, I11 | 6 | U | `TestOffSwitchStopsRunningPuller` |

## Spawn

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| SP-1 | planned | machine ready, repository allowed | `spawn --machine box` | Stub is starting, then running. One remote task. | - | 7 | U, S | `TestRemoteSpawnCreatesOneStubAndOneTask` |
| SP-2 | planned | protocol ranges do not overlap | spawn | Refused before anything is written. Both ranges are named. | - | 7 | U | `TestRemoteSpawnRefusesProtocolMismatch` |
| SP-3 | planned | herdr stopped, hooks missing, or agent missing or logged out | spawn | Refused, with the command to run on box | - | 7 | U | `TestRemoteSpawnRefusesUnreadyMachine` |
| SP-4 | planned | machine unreachable | spawn | Refused at the check, within the time limit. No stub. | I5 | 7 | U | `TestRemoteSpawnRefusesUnreachableMachine` |
| SP-5 | planned | spawn sent | the answer is lost, box did spawn | The puller resolves the key at once, also on a healthy feed, and links the task. No second runner. | I6 | 7 | U | `TestLostSpawnAnswerLinksExistingTask` |
| SP-6 | planned | spawn sent | the answer is lost, box did not spawn | The key is refused on box; the stub fails once; a late command starts nothing | I6 | 7 | U | `TestLostSpawnIsRefusedAndFailsOnce` |
| SP-7 | planned | any | the base push fails or exceeds 120 s | Refused; no stub, no remote task; the text names `machine prepare` | - | 7 | U | `TestRemoteSpawnRefusesWhenBasePushFails` |
| SP-8 | planned | branch exists on the main or in this main's repository on box | spawn | Refused, as today | - | 9 | U | `TestRemoteSpawnRefusesExistingBranch` |
| SP-9 | planned | caller is a runner | spawn | Refused, as today | - | 7 | U | `TestRemoteSpawnRefusedInsideRunner` |
| SP-10 | planned | spawn call still running | the puller looks for doubts | A key whose spawner is alive is not resolved, so it is not refused | I6 | 7 | U | `TestPullerDoesNotRefuseSpawnInFlight` |
| SP-11 | planned | kind without a worktree by default | `__remote spawn` | The remote task has a worktree at the pushed base | - | 4 | U | `TestRemoteTaskAlwaysGetsWorktreeAtBase` |
| SP-12 | planned | any | `--machine` with `--project`, `plan run`, a stage | Refused with a clear message | - | 7 | U | `TestRemoteSpawnRefusesUnsupportedFlows` |
| SP-13 | planned | kind exists on the main only | spawn | Refused; names the kind and box | - | 7 | U | `TestRemoteSpawnRefusesKindMissingOnRemote` |
| SP-14 | planned | base tree uses git LFS or submodules | spawn of a code task | Starts; the output warns what does not travel | - | 9 | U | `TestRemoteSpawnWarnsAboutLFSAndSubmodules` |
| SP-15 | planned | kind writes code | spawn | Refused. Retired by phase 9. | I19 | 7 | U | `TestRemoteSpawnRefusesCodeKinds` |
| SP-16 | planned | prompt holds quotes, `$()`, newlines | spawn | Reaches the runner unchanged; nothing of it is in the argv of `ssh` or of `hrk __remote`. The local `herdr agent prompt` on box has it, as today | I17 | 7 | S | `TestPromptTravelsOnStdinOnly` |
| SP-17 | planned | off switch or `HRK_REMOTE=off` | `spawn --machine` | Refused; no ssh process | I11 | 7 | U | `TestRemoteOffRefusesMachineFlag` |
| SP-18 | planned | same origin key and request sent twice | `__remote spawn` | One task; the second call returns its id | I6 | 4 | U | `TestRemoteSpawnIsIdempotentPerOriginKey` |
| SP-19 | planned | repository not allowed for box | spawn | Refused before any transfer; names `machine repo --allow` | I15 | 7 | U | `TestSpawnNeedsAllowedRepository` |
| SP-20 | planned | main's state folder restored from a backup | a new spawn reuses an old stub id | A new nonce gives a new task; a known key with another request hash is refused | I2 | 4 | U | `TestReusedStubIdNeverAttachesToOldTask` |
| SP-21 | planned | link is `preparing` | the spawner is killed before `sent` | The link is removed, the base ref deleted, and a stub that exists is failed once | I9 | 7 | U | `TestInterruptedSpawnIsCleanedUp` |
| SP-22 | planned | key is `reserved` on box | box loses power after the task was created | The origin is rebuilt from the key stored in the task; the main links it | I6 | 4 | U | `TestOriginIsRebuiltFromTask` |
| SP-23 | planned | the main's clone is shallow, or a partial clone | spawn | Refused, naming `git fetch --unshallow` or the missing objects | - | 7 | U | `TestShallowOrPartialCloneIsRefused` |
| SP-24 | planned | the repository has a failing `pre-push` hook and `push.followTags` | spawn | The base is pushed; the hook did not run; no tag was sent | I8 | 7 | S | `TestBasePushIgnoresHooksAndPushConfig` |
| SP-25 | planned | large repository | `machine prepare box`, interrupted, repeated; then spawn | Prepare completes; the spawn sends only the difference inside its limit | - | 7 | S | `TestPrepareThenSpawnSendsDifference` |
| SP-26 | planned | starting for 10 minutes, link up | - | One news line; the stub stays as it is | I5 | 8 | U | `TestLongStartingStubIsNewsOnce` |
| SP-27 | planned | spawn answer delayed | `spawned` and `failed` arrive on an open feed first | The link is made by the origin key; the stub fails once; the late answer does not move it back | I3 | 6 | U | `TestEventBeforeSpawnAnswerIsNotLost` |
| SP-28 | planned | box | a feed and a resolve with doubts run beside a spawn | All three finish inside their limits; later reports on box are not blocked | I21 | 5 | U | `TestRemoteLocksDoNotDeadlock` |
| SP-29 | planned | any | `spawn --machine` with `--after` or `--checkout-of` | Refused with a clear message: a remote task cannot be a queued child | I18 | 7 | U | `TestRemoteSpawnRefusesQueuedChild` |
| SP-30 | planned | parent is a stub, in any status; also with a second parent that is a local task | local `spawn --after <stub>` | Refused for good, before anything is written; the text says to wait for the `done` and spawn then. A child that an older hrk queued behind a stub is not started: it fails once, with a line that says to spawn it again | I16, I19 | 7 | U | `TestStubIsRefusedAsParent` |
| SP-31 | planned | two mains have a repository of the same name and spawn the same branch name on box | `__remote repo`, then `__remote spawn`, for each | Two repositories and two worktrees; neither spawn fails | I7 | 4 | U, M | `TestTwoMainsSameRepositoryNameDoNotCollide` |
| SP-32 | planned | any | `spawn --machine` with `--review`, or a kind whose config asks for a review | Refused. Retired by phase 11. | I19 | 7 | U | `TestRemoteSpawnRefusesReviewBeforeItShips` |

## News

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| NW-1 | planned | running, main idle | remote reports done | Outputs (and from phase 9 the branch) arrive, then one `done` line wakes the main | I1, I4 | 6, 7 | U, M | `TestPulledDoneWakesIdleMain` |
| NW-2 | planned | running, main in a turn | remote reports done | Appended at once; delivered by the next Stop hook, `wait` or prompt hook | I1 | 6 | U | `TestPulledNewsIsDeliveredAtTurnEnd` |
| NW-3 | planned | running | remote asks | One `needs-human` line. Files that the question names are copied first and the line has their paths on the main; a copy that is late or refused is named as for `done`. The same when the question comes from a status reading. `answer` reaches the runner. | I2 | 6, 7 | U | `TestPulledQuestionIsNewsOnce` |
| NW-4 | planned | running | connection drops, runner reports, connection returns | All events arrive in order, once | I2, I3 | 8 | S | `TestEventsArriveOnceAfterNetworkCut` |
| NW-5 | planned | event read | puller dies before the stub update | Read again; one line | I3 | 6 | U | `TestPullerCrashBeforeStubUpdate` |
| NW-6 | planned | stub updated | puller dies before the append | The link still needs the puller; the update repeats; one line | I3, I20 | 6 | U | `TestPullerCrashBeforeAppend` |
| NW-7 | planned | event appended | puller dies before saving its position | Found in the local log by its identity; no second line, no second Telegram message | I2 | 6 | U | `TestPullerCrashBeforePosition` |
| NW-8 | planned | two mains use one machine | event for main 1 | Only main 1's feed returns it | I2 | 5 | U | `TestFeedReturnsOnlyEventsOfItsMain` |
| NW-9 | planned | same id on both machines | event for remote `t5` | Applied to its stub by origin key, never to local `t5` | I7 | 6 | U | `TestRemoteIdNeverAddressesLocalTask` |
| NW-10 | planned | running | a whole line that is malformed; a log line over the limit, which box's `feed` replaces by its offset range | Skipped and counted; the position moves past it, so a reconnect does not meet it again; later lines are still read | I16 | 6 | U | `TestPullerSkipsBadLineAndGoesOn` |
| NW-11 | planned | running | remote log replaced or shortened | Old position dropped; every stub is settled from `status` before the new position is saved; a terminal stub never goes back to running | I2, I3 | 8 | U | `TestReplacedRemoteLogSettlesFromStatus` |
| NW-12 | planned | running | remote task no longer exists | Stub fails with "box no longer has this task" | I5 | 8 | U | `TestMissingRemoteTaskFailsStub` |
| NW-13 | planned | done | fetch or copy fails, link is up | `done` is shown, loud, says what is missing and where; Telegram is sent; tried again with a growing pause; `release` is refused until the result is there | I4 | 9 | U | `TestDoneWithFailedFetchNamesWhatIsMissing` |
| NW-14 | retired | parent is a stub that wrote code, child is queued | parent done and fetched | Retired before it was built: `spawn --after <stub>` is refused (SP-30), so a stub has no child | - | 9 | U | `TestChildOfStubIsHeldThenStartsFromFetchedBranch` |
| NW-15 | planned | Telegram is set on the main | remote done | One message, from the main | I2 | 6 | U | `TestPulledDoneSendsOneTelegramMessage` |
| NW-16 | planned | done event read | puller killed during the fetch, or after it and before or after the tip was written to the link | The fetch is redone; one line; at no moment does the user's repository hold a commit from box | I3, I4, I19 | 9 | U | `TestPullerCrashDuringFetch` |
| NW-17 | planned | running | event type the main does not mirror, such as `plan-done` or `cleanable` | Never appended; counted; shown by `machine check` | I16 | 6 | U | `TestUnmirroredRemoteEventTypeIsCounted` |
| NW-18 | planned | Telegram is also set on box | remote done | box sends nothing for a task with an origin | - | 4 | U | `TestOriginTaskSendsNoTelegramOnRemote` |
| NW-19 | planned | running | summary holds control characters, an escape sequence or a token | Stored cleaned and redacted, cut at the limit; the line starts with `[box]`, before any other mark | I16 | 6 | U | `TestPulledTextIsMarkedCleanedAndRedacted` |
| NW-20 | planned | main session closed | remote reports done | The puller appends and sends Telegram; the next session delivers the line | I1 | 6 | U | `TestPullerWorksWithoutMainSession` |
| NW-21 | planned | running | a status reading and a log event describe the same change | One line | I2 | 6 | U | `TestStatusAndEventDoNotDouble` |
| NW-22 | planned | several processes start a puller at once | all run | One holds the lock; the others exit without ssh | I12 | 6 | U | `TestOnePullerPerMachine` |
| NW-23 | planned | puller running on a healthy feed | the hrk binary on disk changes | The puller re-executes the new binary before it applies the next event | I12 | 6 | S | `TestPullerReExecutesNewBinary` |
| NW-24 | planned | done | an output is a symbolic link, has `..`, an absolute path, or exceeds the limits | Not written; the `done` line says how many were refused | I16 | 6 | U | `TestUnsafeOutputsAreRefused` |
| NW-25 | planned | running | remote event times are an hour ahead | Local events carry the main's time; order is log order | I12 | 6 | U | `TestPulledEventsUseMainClock` |
| NW-26 | planned | running, feed caught up | box wrote `done` to the task and lost the event | Two status readings 10 s apart settle the stub, with one line | I3 | 6 | U | `TestLostRemoteEventIsSettledFromStatus` |
| NW-27 | planned | the only live task is a stub | the puller is killed between the stub update and the append; then only the Stop hook runs | The hook does not report idle; a puller starts; the line arrives | I20 | 6 | U | `TestHalfAppliedEventKeepsMainAwake` |
| NW-28 | planned | settled, not reopened by the main | box sends another `done` for it | Not applied; counted; one line names box | I16 | 6 | U | `TestSettledLinkTakesNoMoreEvents` |
| NW-29 | planned | done with 300 MB of outputs | the link is cut every few minutes | Within 5 minutes `done` is applied as "outputs missing, still trying"; later events flow; the copy resumes per file and completes | I3, I4 | 6 | S | `TestSlowCopyDoesNotBlockNews` |
| NW-30 | planned | Telegram set under one Claude config folder, or through `TELEGRAM_STATE_DIR` | the puller was started by a process under another, or without that variable | The message is sent with the stub's stored context | - | 6 | U | `TestTelegramUsesStubContext` |
| NW-31 | planned | pi or omp main | remote done; an outage | The bridge delivers both, with batch and receipt as today | I1 | 6, 8 | U | `TestBridgeDeliversPulledNews` |
| NW-32 | planned | two labelled mains in the same folder (`a@<path>`, `b@<path>`) use box | events for each | Each owner gets the lines of its own stubs only, and a live stub of one owner does not keep the other from reporting idle | I1 | 6 | U | `TestTwoOwnersShareOneMachine` |
| NW-33 | planned | research task ended: done, failed or stopped | the outputs were acknowledged and the runner was closed, in either order, also by `keep --off` while no watcher runs | box removes the workspace, worktree, branch and base ref; a dirty tree or commits are kept and named in a line | I9 | 7 | U | `TestFinishedResearchTaskLeavesNothingOnRemote` |
| NW-34 | retired | done, queued child | stub's `done` | Retired before it was built: `spawn --after <stub>` is refused (SP-30), so a stub has no child | - | 9 | U | `TestStubDoneIsNeverChainInternal` |
| NW-35 | planned | done | box left uncommitted files, or HEAD on another branch | The line says what is not on the main; cleanup is not offered | I4, I9 | 9 | U | `TestWorkThatDidNotTravelIsNamed` |
| NW-36 | planned | done of a code task | the link is cut every few minutes during the result fetch | Within 5 minutes `done` is applied as "branch missing, still trying"; later events flow; the fetch completes later | I3, I4 | 9 | S | `TestSlowFetchDoesNotBlockNews` |

## Partition and machine failure

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| PF-1 | planned | running | unreachable for under 5 minutes | No news; `list` shows the age of the last contact | I5 | 8 | U | `TestShortOutageIsNoNews` |
| PF-2 | planned | running | 5 minutes of observed failure | One `machine-unreachable` line for each owner with a live stub there; sent to Telegram; shown by `hrk wait <stub>`. The task stays running. | I5 | 8 | U | `TestOutageBecomesOneLinePerOwner` |
| PF-3 | planned | after PF-2 | machine is back | One quiet `machine-back` line, then the events that were missed | I3 | 8 | U | `TestMachineBackIsQuietThenMissedEvents` |
| PF-4 | planned | running | link flaps | At most one line for each outage longer than 5 minutes | - | 8 | U | `TestFlappingLinkDoesNotRepeatNews` |
| PF-5 | planned | running | remote herdr stopped | One line naming box and the command to start it. The task does not fail. | I5 | 8 | U | `TestStoppedRemoteHerdrIsNamed` |
| PF-6 | planned | running | box reboots, herdr is back, agent is gone | The remote watcher reports the runner lost; the stub fails once; from phase 9 the branch is still fetched | I5 | 8, 9 | U, M | `TestLostRemoteRunnerFailsStubOnce` |
| PF-7 | planned | running | main machine sleeps or reboots | The next hrk process starts the puller and all events arrive once | I3 | 8 | U | `TestEventsArriveAfterMainRestart` |
| PF-8 | planned | running | the feed's connection is dead but not closed | The puller reconnects within about 30 s; the old feed ends within 45 s | - | 8 | S | `TestSilentFeedIsReplaced` |
| PF-9 | planned | running | box is gone for good | `machine remove --force` fails the stubs, says that unfetched work is lost, and prints the runbook's revoke list | I9 | 7 | U | `TestForcedRemoveFailsStubsAndListsCredentials` |
| PF-10 | planned | running | box's host key changes | One line naming the host key; nothing is sent; the task stays running | I8 | 8 | S | `TestChangedHostKeyIsNewsNotOutage` |
| PF-11 | planned | running | main sleeps 8 hours, wakes offline for a minute | No `machine-unreachable` line | - | 8 | U | `TestSleepGapDoesNotCountAsOutage` |
| PF-12 | planned | running | the puller is killed | The next `wait`, Stop hook, `spawn`, `list` or `machine check` starts it, and a `wait` or hook that is already waiting does so within about a minute; nothing lost or doubled | I3 | 6 | U, S | `TestKilledPullerIsRestarted`, `TestKilledBuiltPullerLosesNothing` |
| PF-13 | planned | running | the remote watcher is killed | Started again by the next feed (from phase 5) or check | I13 | 4, 5 | U | `TestKilledRemoteWatcherIsRestarted` |
| PF-14 | planned | running, main machine off | the runner stalls, blocks on a prompt, or its agent dies | The remote watcher does what a local `wait` does: it nudges, records `stalled`, or fails the lost task | I13 | 4, 8 | U, M | `TestRemoteWatcherActsWithoutFeed` |
| PF-15 | planned | a process has an ssh child | it gets `SIGUSR2` or `SIGTERM`, or exits | No ssh child and no lock remain | I18 | 6 | S | `TestNoSSHChildOutlivesItsParent` |
| PF-16 | planned | feed running | its ssh client dies | The feed ends at stdin EOF | - | 5 | S | `TestFeedEndsOnStdinEOF` |
| PF-17 | planned | running | ssh authentication fails | Its own line, once until a connection succeeds, however often the puller is started; after 3 failures the puller exits; a later starter with a good agent socket pulls | I5 | 8 | U | `TestAuthenticationFailureIsNamedAndRetriedByNextStarter` |
| PF-18 | planned | puller about to exit | a spawn writes a new link at that moment | The link is pulled: the exiting puller takes the lock back, or the new one gets it | I20 | 6 | U | `TestLinkWrittenDuringPullerExitIsPulled` |
| PF-19 | planned | Stop hook or prompt hook | ssh to box stalls | The hook returns as fast as with no machine | I10, I18 | 6 | S | `TestHooksNeverWaitForNetwork` |
| PF-20 | planned | watcher alive for another task | a finished task is reopened and stalls | It is watched again; an ordinary `wait` behaves as before | I13 | 4 | U | `TestReopenedTaskIsWatchedAgain` |
| PF-21 | planned | running | connects succeed but a pending event makes no progress for 5 minutes | Counts as an outage: one `machine-unreachable` line | I5 | 8 | U | `TestNoProgressCountsAsOutage` |
| PF-22 | planned | running | a stub passes its lifetime limit of events or bytes | The machine is quarantined; one line. Lifting the quarantine restarts the counters, so the next event does not quarantine it again | I16 | 8 | U | `TestLifetimeLimitQuarantinesMachine` |
| PF-23 | planned | the last origin task on box is done; no feed, main machine off | its close time passes | The watcher closes the runner on time, then exits | I13 | 4 | U | `TestRemoteWatcherClosesFinishedRunners` |

## Control

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| CT-1 | planned | running | `send`, link good | Delivered once | I6 | 7 | U | `TestSendToStubIsDeliveredOnce` |
| CT-2 | planned | done | `send` | Remote reopens the task; the stub is running; its next report is news | - | 7 | U | `TestSendReopensDoneStub` |
| CT-3 | planned | running | `send` or `answer` times out | Retried with the same request id inside 30 s (the answer `in progress` means: ask again), then reported as unknown; never queued | I6 | 7 | U | `TestSendTimeoutIsUnknownAndNotQueued` |
| CT-4 | planned | running | `stop`, link good | Both sides stopped; one quiet line | - | 7 | U | `TestStopStopsBothSides` |
| CT-5 | planned | running | `stop`, unreachable | The command says the stop is pending; the stub is unchanged; delivered on reconnect; then one `stopped` line | I6 | 7 | U | `TestStopWhileUnreachableIsDeliveredLater` |
| CT-6 | planned | any | `peek`, unreachable | Fails within 15 s | - | 7 | U | `TestPeekFailsFastWhenUnreachable` |
| CT-7 | planned | done, not fetched | cleanup | Refused until the commits are on the main, in quarantine or released; a result that is not merged is kept after that too, as today | I9 | 9 | U | `TestCleanupRefusedBeforeFetch` |
| CT-8 | planned | done, merged | cleanup | Local branch, the kit's refs in the user's and in the quarantine repository, remote worktree, remote branch and base refs are removed. Nothing is removed while a newer result of the stub is not merged, also one that nobody released | I9 | 9 | U | `TestCleanupRemovesBothSides` |
| CT-9 | planned | local branch moved on, or checked out | the result is released | The branch is untouched; the line names the kit's ref | I9, I19 | 9 | U | `TestDivergedLocalBranchIsLeftAlone` |
| CT-10 | planned | stub is active | `machine remove` | See MC-8 | I9 | 6 | U | `TestMachineRemoveRefusesWhileWorkRemains` |
| CT-11 | planned | done | `send` times out | Reported as unknown; the puller resolves the request at once: applied, and the stub is running; or refused, and the stub stays done with no news; or unknown for good (CT-28). A late arrival does nothing. | I6 | 7 | U | `TestUnknownSendIsResolvedAtOnce` |
| CT-12 | planned | any | `focus` | Refused, naming box and the remote pane | I7 | 7 | U | `TestFocusOnStubIsRefused` |
| CT-13 | planned | running, also as the only stub, with no puller alive | a binary without this feature ran `stop`, or `report done`, `failed` or `needs-human` with `--task`, on the stub | The link is not settled, so the next starter starts a puller, and `machine remove` is refused until then. After `stop` it delivers the stop. After `report` it sets the stub back from box's status, with one line | I6, I9 | 7 | U, C | `TestStubStoppedByOldBinaryIsReconciled` |
| CT-14 | planned | running | the same request id arrives twice, also after `ack-outputs` for its task | Applied once; the second answer is `already-applied` | I6 | 5 | U | `TestRemoteRequestIsAppliedOnce` |
| CT-15 | planned | box has a live origin task without a link | `machine check` | Listed for this main; counted for other mains; `machine stop-leftover box [--main <id>]` stops them | - | 8 | U | `TestLeftoverRemoteTasksAreListedAndStopped` |
| CT-16 | planned | running | `keep`, `keep --off` | Passed through; the close time is computed on box | - | 7 | U | `TestKeepIsPassedThrough` |
| CT-17 | planned | done, cleanup requested | box unreachable | The local part is done; the remote part is pending and delivered on reconnect, also when no stub is live; meanwhile the main may report idle | I20 | 9 | U | `TestRemoteCleanupIsDeliveredLater` |
| CT-18 | planned | any | `sync` on a stub; `review` on a stub; `report done`, `failed` or `needs-human` with `--task` on a stub | Refused with a clear message. A report writes nothing: the status is unchanged, there is no event, and no child starts. The `review` part is retired by phase 11 (RV-4). | I4 | 7 | U | `TestSyncAndReviewRefusedOnStub` |
| CT-19 | planned | done, reopened by `send`, done again | second result | Fetched again into quarantine; it needs a release of its own, which then moves the local branch forward | I4, I19 | 9 | U | `TestReopenedStubFetchesAgain` |
| CT-20 | planned | request recorded as `started` on box | the same id arrives again: while the first process is alive; after it died before acting; after it typed the prompt and then could not write the state, and its answer was lost | Alive: `in progress`, and nothing runs twice. Dead: `stop`, `keep`, `cleanup` run again; `send` and `answer` answer by evidence (CT-28). An error after herdr was asked to type is `unknown` too, or `applied` when the task carries the request id, never `failed`: the prompt is typed once. A `failed` request, refused before typing, runs again. | I6 | 5 | U | `TestRecordedButUnappliedRequestIsNotCalledApplied` |
| CT-21 | planned | running | `stop` on a stub | No note about files left in the main's checkout | I7 | 7 | U | `TestStopOnStubPrintsNoLocalFilesNote` |
| CT-22 | planned | done, fetched | cleanup, but box's HEAD is not the named tip or its tree is dirty | The remote part is refused and says why; nothing is removed | I9 | 9 | U | `TestRemoteWorktreeKeptWhenItHoldsMore` |
| CT-23 | retired | parent stub done, result not fetched | `spawn --after <stub>` typed now | Retired before it was built: `spawn --after <stub>` is refused (SP-30), so a stub has no child | - | 9 | U | `TestLateChildOfUnfetchedStubWaits` |
| CT-24 | planned | done research stub, outputs acknowledged, close time not passed | `send` | The task is reopened as in CT-2; nothing was removed on box | I9 | 7 | U | `TestSendAfterAcknowledgementStillReopens` |
| CT-25 | planned | done, `send` in flight; or box is already done while the stub is still running, and `send` is typed | `sent` and a quick `done` arrive on the feed before the answer to `send`; or the first `done` is applied after the `send` | All are applied, in order, once; the link ends `linked` or settled by the last `done`; no line blames box; the audit is clean | I2, I3 | 7 | U | `TestEventsOfReopenedStubArriveBeforeAnswer` |
| CT-26 | retired | a stub is done, its child is queued (for a code stub: its fetch failed) | a Stop hook of v0.29.0 settles waiting tasks | Retired before it was built: `spawn --after <stub>` is refused (SP-30), so a stub has no child | - | 9 | U, C | `TestOldHookCannotStartChildOfStub`; the v0.29.0 job |
| CT-27 | planned | `send` or `answer` still running on the main, or `started` with a live process on box | the puller looks for doubts | The request is not resolved and not refused; the message arrives once | I6 | 7 | U | `TestPullerDoesNotRefuseSendInFlight` |
| CT-28 | planned | `send` to a done stub; box kills the `ctl send` process with the ssh session, after the prompt was typed | it died before the task was written; or after that and before the `sent` event, and the agent reports `done` before the puller resolves the request | Before: `unknown` for good, never `refused`; one line says that box did not reopen the task and names `peek`, `keep` and `send`; a report on it is refused as today, nothing waits for one, and the main may report idle; the kit types nothing twice; a new `send` reopens the task and its result arrives. After: `applied`; box writes the missing `sent` with the id before the `done`, once, and both apply in order | I3, I6 | 5, 7 | U | `TestKilledSendIsResolvedFromEvidence` |

## Results and trust on the main

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| TR-1 | planned | a result in quarantine | `hrk release <stub>` on a terminal, confirmed | Prints the number of commits and the diffstat, and flags CI, agent-config, hook, manifest and build paths that any commit in `base..tip` changes, also one that a later commit restores; then exactly the commit that was shown is imported, also when a second `done` arrived meanwhile; interrupted and run again, it completes | I19 | 9 | U | `TestReleaseImportsExactlyTheShownCommit` |
| TR-2 | retired | child of a stub | its prompt is built | Retired before it was built: `spawn --after <stub>` is refused (SP-30), so a stub has no child | - | 9 | U | `TestStubParentInputsAreFenced` |
| TR-3 | planned | done, code task | the line is printed | Holds the short commit id and the command that shows the diff in the quarantine repository; has `changes CI files` right after the `[box]` marker when `base..tip` touches `.github/` or `bitbucket-pipelines.yml`, from the task's own base | I19 | 9 | U | `TestDoneLineNamesCommitAndCIChanges` |
| TR-4 | planned | done | the fetch would pass the size limit, the tip's tree unpacks to more than the limit, or the disk is low | Stopped, and no result is recorded; the line says so | I16 | 9 | U | `TestOversizedFetchStaysInQuarantine` |
| TR-5 | planned | result fetch | box offers extra refs, tags, a submodule, a corrupt object | Only the one result ref is written, in the quarantine repository; the corrupt object is refused | I16 | 9 | U | `TestFetchWritesOnlyTheResultRef` |
| TR-6 | planned | any | a remote answer names a local path or ref | Ignored: paths and refs are built on the main | I16 | 6, 9 | U | `TestRemoteCannotChooseLocalPath` |
| TR-7 | planned | one fetch brought commits A and B on the task's base; nothing was released; also after box, the last machine, was removed | a local task with `--base` on A, on B or on the stub's branch name; also one queued behind a local parent | Refused or failed as for any unknown commit; no worktree is created and nothing runs; the user's repository resolves neither A nor B | I19 | 9 | U | `TestUnreleasedCommitsAreNotInTheRepository` |
| TR-8 | planned | the result was released; also after it was pushed, merged on origin and fetched from there | later local tasks and `hrk sync` on it; then a second `done` of the same stub | They work and nothing asks again; the second result stays in quarantine until a release of its own | I19 | 9 | U | `TestReleasedCodeIsOrdinaryCode` |
| TR-9 | retired | child of a stub that wrote no code, spawned without a gate of the user's | parent done, outputs copied | Retired before it was built: `spawn --after <stub>` is refused (SP-30), so a stub has no child | - | 9 | U | `TestChildOfResearchStubIsFencedNotHeld` |
| TR-10 | planned | a result in quarantine | `release <stub>` without a terminal; a Telegram reply tagged with the stub, such as "ok", or an untagged one | Nothing is imported; the first two name `hrk release <stub>` at a terminal; an untagged reply does not count the stub as waiting. A held local task is released from Telegram as today | I19 | 9 | U | `TestResultIsReleasedOnlyAtATerminal` |
| TR-11 | retired | child of a stub, spawned with `--gate human` or `--base`; or queued by an older binary, so the link has no record of it | parent done; later a release | Retired before it was built: `spawn --after <stub>` is refused (SP-30), so a stub has no child | - | 9 | U | `TestUserGateAndBaseOnChildOfStubAreKept` |
| TR-12 | planned | a result in quarantine; a local runner is working | `hrk sync <task> --from` its tip, an earlier commit of it, or the kit's ref of the stub | Refused before any merge, because git cannot resolve it; nothing is sent to the runner. After the release the same sync works | I19 | 9 | U | `TestSyncRefusesUnreleasedRemoteCode` |

## Git access

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| GM-1 | planned | any | any task | The kit's repository on box has no git remote; no kit code path contacts origin from box | I14 | 9 | U | `TestNoneModeHasNoPublishRemote` |
| GM-2 | retired | `git: branch`, target recorded | done, result fetched | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestBranchModePublishesFetchedCommitUnderPrefix` |
| GM-3 | retired | `git: branch` | branch name such as `../x`, `refs/heads/main`, a leading `/`, the default branch | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestPublishRefNeverLeavesPrefix` |
| GM-4 | retired | `git: branch` | the publish is rejected or times out | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestFailedPublishDoesNotFailTask` |
| GM-5 | retired | `git: branch` or `full`, no target recorded | spawn of a code task | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestBranchModeNeedsRecordedTarget` |
| GM-6 | retired | any | `machine repo --url` names a target that is not allowed | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestRealRepositoryIsNotAPublishTarget` |
| GM-7 | retired | target recorded | `machine check` | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestCheckReportsRepositoryProtection` |
| GM-8 | planned | any | any git call of this feature | The wrapper refuses a merge, a force flag and a `+` refspec outside the kit's own refs | I14 | 7, 9 | U | `TestGitWrapperRefusesMergeAndForce` |
| GM-9 | retired | `git: full` | `spawn --pr`; done, result fetched and published | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestFullModeMainOpensOneVerifiedDraftPullRequest` |
| GM-10 | retired | `git: full`, pull request exists | reopened task is done again | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestSecondDoneReusesPullRequest` |
| GM-11 | retired | `git: none` or `branch` | `spawn --pr` | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestPullRequestFlagNeedsFullMode` |
| GM-12 | retired | `git: branch` | spawn | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestBranchModeFetchesBeforeBasePush` |
| GM-13 | retired | scratch repositories | the GitHub checklist with the machine's key and with the main's login | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | M | phase 10 checklist |
| GM-14 | retired | any mode | a target URL holds a credential; a git error holds a token | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing; redaction stays with MC-20 and NW-19 | - | 10 | U | `TestNoCredentialIsStoredOrPrinted` |
| GM-15 | retired | `git: branch` or `full` | box published another commit than the one fetched | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestPublishedCommitMustEqualFetchedTip` |
| GM-16 | retired | `git: branch` | `machine set box --git none` | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestBackToNoneRemovesPublishRemote` |
| GM-17 | retired | `git: branch` | the Stop hook writes a held `done` that a later message supersedes | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestOnlyPullerTriggersPublish` |
| GM-18 | planned | any | `machine check`, and box has a `gh` hosts file or a `~/.git-credentials` file, or `GH_TOKEN` or `GITHUB_TOKEN` is set there | A warning that the kit needs no such login and every agent on box can use it; `gh` is not run and nothing is read; the output says what is not seen: an ssh key that a git host accepts, a login kept only in a keyring, a token set only in a herdr pane's environment, and that a leftover file may mean nothing | I22 | 3 | U | `TestCheckWarnsAboutUnneededLogin` |
| GM-19 | planned | any | every request the main can send to box; the code of the remote verbs | No request asks box to push to a git host or to open a pull request, and no remote verb calls `gh` | I22 | 5, 11 | U | `TestRemoteNeverOpensPullRequest` |
| GM-20 | retired | `git: branch` or `full` | the key for a target is an account key | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U, M | `TestAccountKeyIsRefusedForPublishing`; phase 10 checklist |
| GM-21 | retired | `git: branch` or `full` | code spawn whose base was not pushed yet | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestUnpushedBaseIsNotPublishedWithoutConsent` |
| GM-22 | retired | `git: full`, `spawn --pr` | `gh` on the main has another login than at spawn | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestPullRequestUsesTheAccountRecordedAtSpawn` |
| GM-23 | retired | `git: full` | `spawn --pr` for a repository with a self-hosted runner | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestPullRequestRefusedWithSelfHostedRunner` |
| GM-24 | retired | `git: branch` or `full` | GitHub cannot be reached at a code spawn | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestGitHubOutageDoesNotBlockSpawn` |
| GM-25 | retired | `git: full`, `spawn --pr` | done; the result changes a file under `.github/` | Retired before it was built: git modes `branch` and `full` are left for later, so box publishes nothing | - | 10 | U | `TestNoPullRequestWhenResultChangesWorkflows` |

## Compatibility

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| CO-1 | planned | a hook or `wait` of v0.29.0 still running | a stub exists | It shows pulled news and leaves the stub alone, except `stop`, `keep` and `report --task` typed by hand (CT-13) | I7 | 6 | U, C | `TestBackstopIgnoresStub`; the v0.29.0 job |
| CO-2 | planned | no machine registered | any command | Same output and files as today, and no ssh process | I11 | 3 | U | `TestNoMachineMeansNoChange` |
| CO-3 | planned | box upgraded during a run | feed reconnects | Works when the protocol ranges overlap; otherwise one line asks for an upgrade, nothing is applied, the task stays running | I5 | 8 | U | `TestProtocolMismatchIsOneLine` |
| CO-4 | planned | stub exists | a process rewrites the task without the `machine` field | The link is intact; the puller still applies events | I7 | 6 | U | `TestLinkSurvivesTaskRewrite` |
| CO-5 | planned | stubs exist | `hrk doctor` | No finding for a correct stub, one whose result is not released, or a tombstoned stub; a finding for a link without a task and a `preparing` link with a dead spawner | I7 | 6 | U | `TestDoctorKnowsStubs` |
| CO-6 | planned | remote has an origin task | an older hook process on box rewrites it | `origins.json` still names it; the feed still returns its events | I13 | 4 | U | `TestOriginSurvivesTaskRewrite` |
| CO-7 | planned | `links.json` or `origins.json` has a newer format version | a binary of an older format runs | It does not write the file and says "upgrade hrk" | I12 | 6 | U | `TestNewerLinkFormatIsNotRewritten` |
| CO-8 | planned | a link needs the puller | `hrk upgrade` to a version without this feature | Refused | I3 | 6 | U | `TestDowngradeRefusedWhileWorkRemains` |
| CO-9 | planned | a running stub | a schema migration is due | The stub does not count as a live local runner | I7 | 6 | U | `TestStubDoesNotBlockMigration` |

## Security of the transport

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| SE-1 | planned | the user's environment holds secrets; the ssh config has `SendEnv *` and `SetEnv` | any ssh call | Only the allowlisted variables exist in the child; `machine add` warned about `SetEnv` | I8 | 3 | S | `TestSSHChildEnvironmentIsAllowlisted` |
| SE-2 | planned | the ssh config sets `ForwardAgent`, `RemoteForward`, `ControlMaster`, `PermitLocalCommand`, `UpdateHostKeys` | any ssh call | None is active on the kit's connection | I8 | 3 | S | `TestSSHConfigExtrasAreOff` |
| SE-3 | planned | git transfer | base push, result fetch | git's ssh has the same options and environment; no hook runs; a rewritten URL is refused | I8 | 7, 9 | S | `TestGitUsesHardenedSSH` |
| SE-4 | planned | spawn | request sent to box | Holds no local config folder path, no setup command, no git identity, no Telegram value, no environment of the main | I8 | 7, 9 | U | `TestSpawnRequestHoldsNoLocalSecrets` |
| SE-5 | planned | running | a feed that box's own `feed` would not send: lines without end, or one 1 GB line on the stream | Memory stays bounded; the feed is cut and the position stays; one line names box, once until an event is applied again | I16 | 6 | U | `TestFeedFloodIsBounded` |
| SE-6 | planned | box | `__remote repo` | The repositories folder has mode 0700; `check` reports another mode | I8 | 4 | U | `TestRepositoriesFolderIsPrivate` |
| SE-7 | planned | the route to box uses a jump host | `machine add` | The proxy is shown in the confirmed route and named as the user's own configuration | I8 | 3 | S | `TestJumpHostIsShownInRoute` |

## Audit and review

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| AU-1 | planned | a mirrored remote event is missing in the main's log | `machine check box --audit` | Names it; exit 1 | I3 | 8 | U | `TestAuditFindsMissingEvent` |
| RV-1 | planned | `spawn --machine box --review` | spawn; writer done | Refused at spawn when the reviewer's agent is missing or logged out on box. Otherwise the reviewer runs on box in the writer's checkout, one round as a local review; it is a queued task on box from the spawn on, and both have stubs made at spawn; whatever its kind, its stub is handled as a task that wrote no code: no result fetch, outputs copied and acknowledged, and box's removal check leaves the writer's checkout alone; the `review-verdict` is written and mirrored once, also when the follow-up and the watcher both read the task before the first write, and the stub shows it, also when it comes more than 60 s after the reviewer's `done` as the last task on box, or only through a status reading; the `done` is the one news line. The reviewer's agent that is checked is the one box picks, which can be the writer's harness when no other is installed | I19 | 11 | U | `TestReviewOfRemoteTaskRunsOnRemote` |
| AU-2 | planned | an event is doubled, or two are out of order | audit | Names them; exit 1 | I2 | 8 | U | `TestAuditFindsDoubledAndReorderedEvents` |
| RV-2 | planned | box | `machine upgrade box`, protocol ranges overlap after it | Upgraded; both versions printed; live runners go on; puller and watcher re-execute | - | 11 | U, M | `TestMachineUpgradeKeepsRunsAlive` |
| AU-3 | planned | the feed's filter wrongly drops an event of this main | audit | Found, because the audit reads the raw log and `origins.json` | I3 | 8 | U | `TestAuditDoesNotTrustTheFeedFilter` |
| RV-3 | planned | box | `machine upgrade box`, ranges would not overlap | Refused before anything is installed; says which side to upgrade first | - | 11 | U | `TestMachineUpgradeRefusedOnProtocolGap` |
| AU-4 | planned | all good | audit | Exit 0; the task counts of both machines are equal | I2, I3 | 8 | U | `TestAuditCleanRun` |
| RV-4 | planned | writer stub done, verdict asked for changes, the main sent them | `review <writer stub>` | A new reviewer runs on box in the writer's checkout, with its own stub, started by a keyed spawn request of its own that is resolved like any spawn when its answer is lost; no fetched code is opened on the main | I19 | 11 | U | `TestSecondReviewOfStubRunsOnRemote` |
| AU-5 | planned | the remote log was replaced since the last audit, holds event types the main does not mirror, or holds events the puller left out on purpose (a bad line, a change already taken from a status reading, an event for a settled link) | audit | The span it could not compare is named and the exit code is 1, never a silent pass; unmirrored types, and events inside an offset range that the puller stored for the machine with a reason, are counted, not reported as missing; ranges merged past the cap are a span it could not compare | I3 | 8 | U | `TestAuditNamesWhatItCouldNotCompare` |
| RV-5 | planned | `spawn --machine box --review`, the writer runs for hours | the spawn answer is lost; 10 minutes pass; box loses the writer's follow-up or reboots at that moment; `stop` on the reviewer's stub; the writer fails; box died between creating the writer and creating the reviewer | `resolve` returns both task ids. The reviewer's stub stays `starting` with no "starting for 10 minutes" line while the writer runs; box's own sweep starts a reviewer whose follow-up was lost, and one that is still queued 10 minutes after its writer ended is one line; `stop` stops the queued task and the stub is `stopped`; a failed writer fails the reviewer, as locally; the reviewer's key is rebuilt from its task. In the last case a repeat with the same hash creates the missing reviewer; with a dead spawner the reviewer's key is refused and its stub fails once, naming `review <writer stub>`. A reviewer that failed, was stopped or was never created is waited for by nobody: once its outputs are settled the puller exits and `machine remove` works | I6, I13, I20 | 11 | U | `TestReviewerStubWaitsForWriter` |

## Platforms

| ID | Status | State | Event | Expected result | Invariant | Phase | Level | Test |
|---|---|---|---|---|---|---|---|---|
| OS-1 | planned | Linux box, linger on, herdr as a user service | every ssh session ends | The runner and herdr keep running (phase 2, with the released hrk); the watcher does too (phase 4, the first with one) | I13 | 2, 4 | M | gate step 3; phase 4 checklist |
| OS-2 | planned | Linux box | reboot | herdr starts by itself; lost runners are reported | I13 | 2, 8 | M | gate step 9 |
| OS-3 | planned | macOS box | every ssh session ends | The runner, the watcher and herdr keep running | I13 | 12 | M | phase 12 checklist |
| OS-4 | planned | macOS box | idle for an hour during a task, also across a handoff | No idle sleep while the task is live | - | 12 | U (macOS), M | `TestDarwinTaskHoldsSleepAssertion` |
| OS-5 | planned | macOS box | login keychain locked | `machine check` names the login step that works over ssh | - | 12 | M | phase 12 checklist |
| OS-6 | planned | macOS | whole Go test suite | Passes on the macOS CI runner | - | 12 | CI | CI job |
| OS-7 | planned | WSL2 box | all Windows terminals closed for 30 minutes during a task | The runner is still alive | I13 | 13 | M | phase 13 checklist |
| OS-8 | planned | WSL2 box | `machine check` | Names WSL2 and prints the idle settings as "could not verify" | - | 13 | U | `TestCheckNamesWSLRequirements` |
| OS-9 | planned | native Windows | hrk as a remote | Decided in phase 14 | - | 14 | - | - |
| OS-10 | planned | macOS box | reboot with nobody logged in; logout of the desktop | herdr is back, or `machine check` says that herdr needs a logged-in session, as the chosen set-up documents; the outage rule applies meanwhile | I5 | 12 | M | phase 12 checklist |
