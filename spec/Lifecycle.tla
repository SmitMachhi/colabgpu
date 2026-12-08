---- MODULE Lifecycle ----
EXTENDS Integers, FiniteSets

CONSTANTS MaxRuntimes, SkipCancelDelete, LocalOnlyReconcile

VARIABLES phase, serverRuntimes, localLeases, unrecorded

vars == <<phase, serverRuntimes, localLeases, unrecorded>>
RuntimeIds == 1..MaxRuntimes

TypeOK ==
    /\ phase \in {"idle", "assigning", "running", "agent", "stopping", "crashed", "reconciled", "done"}
    /\ serverRuntimes \subseteq RuntimeIds
    /\ localLeases \subseteq RuntimeIds
    /\ unrecorded \subseteq RuntimeIds

Init ==
    /\ phase = "idle"
    /\ serverRuntimes = {}
    /\ localLeases = {}
    /\ unrecorded = {}

StartAssign ==
    /\ phase \in {"idle", "reconciled"}
    /\ Cardinality(serverRuntimes) < MaxRuntimes
    /\ phase' = "assigning"
    /\ UNCHANGED <<serverRuntimes, localLeases, unrecorded>>

AssignSucceed ==
    /\ phase = "assigning"
    /\ \E r \in RuntimeIds \ serverRuntimes :
        /\ serverRuntimes' = serverRuntimes \cup {r}
        /\ unrecorded' = unrecorded \cup {r}
        /\ phase' = "running"
        /\ UNCHANGED localLeases

AssignRetryBusy ==
    /\ phase = "assigning"
    /\ UNCHANGED vars

RecordLease ==
    /\ phase = "running"
    /\ unrecorded /= {}
    /\ \E r \in unrecorded :
        /\ localLeases' = localLeases \cup {r}
        /\ unrecorded' = unrecorded \ {r}
        /\ UNCHANGED <<phase, serverRuntimes>>

LaunchAgent ==
    /\ phase = "running"
    /\ unrecorded = {}
    /\ serverRuntimes /= {}
    /\ phase' = "agent"
    /\ UNCHANGED <<serverRuntimes, localLeases, unrecorded>>

ExitAgentOrError ==
    /\ phase \in {"running", "agent"}
    /\ phase' = "stopping"
    /\ UNCHANGED <<serverRuntimes, localLeases, unrecorded>>

CancelAssigning ==
    /\ phase = "assigning"
    /\ phase' = "stopping"
    /\ UNCHANGED <<serverRuntimes, localLeases, unrecorded>>

StopDeleteOne ==
    /\ phase = "stopping"
    /\ ~SkipCancelDelete
    /\ serverRuntimes /= {}
    /\ \E r \in serverRuntimes :
        /\ serverRuntimes' = serverRuntimes \ {r}
        /\ localLeases' = localLeases \ {r}
        /\ unrecorded' = unrecorded \ {r}
        /\ UNCHANGED phase

StopFinish ==
    /\ phase = "stopping"
    /\ (SkipCancelDelete \/ serverRuntimes = {})
    /\ phase' = "done"
    /\ UNCHANGED <<serverRuntimes, localLeases, unrecorded>>

HardKill ==
    /\ phase \in {"assigning", "running", "agent", "stopping"}
    /\ phase' = "crashed"
    /\ UNCHANGED <<serverRuntimes, localLeases, unrecorded>>

NextStartReconcile ==
    /\ phase = "crashed"
    /\ phase' = "reconciled"
    /\ IF LocalOnlyReconcile
       THEN /\ serverRuntimes' = serverRuntimes \ localLeases
            /\ localLeases' = {}
            /\ unrecorded' = unrecorded \ localLeases
       ELSE /\ serverRuntimes' = {}
            /\ localLeases' = {}
            /\ unrecorded' = {}

Next ==
    \/ StartAssign
    \/ AssignSucceed
    \/ AssignRetryBusy
    \/ RecordLease
    \/ LaunchAgent
    \/ ExitAgentOrError
    \/ CancelAssigning
    \/ StopDeleteOne
    \/ StopFinish
    \/ HardKill
    \/ NextStartReconcile

CleanExitZeroRuntimes == (phase = "done") => (serverRuntimes = {})
BoundedLiveRuntimes == Cardinality(serverRuntimes) <= MaxRuntimes
ReconciledAfterCrash == (phase = "reconciled") => (serverRuntimes = {})

====
