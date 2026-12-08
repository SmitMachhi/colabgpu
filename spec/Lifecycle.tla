---- MODULE Lifecycle ----
EXTENDS Integers, FiniteSets

CONSTANTS MaxRuntimes, SkipCancelDelete, LocalOnlyReconcile

VARIABLES phase, pendingAssign, serverRuntimes, localLeases, unrecorded

vars == <<phase, pendingAssign, serverRuntimes, localLeases, unrecorded>>
RuntimeIds == 1..MaxRuntimes

TypeOK ==
    /\ phase \in {"idle", "assigning", "running", "agent", "sleeping", "stopping", "crashed", "reconciled", "done"}
    /\ pendingAssign \in BOOLEAN
    /\ serverRuntimes \subseteq RuntimeIds
    /\ localLeases \subseteq RuntimeIds
    /\ unrecorded \subseteq RuntimeIds

Init ==
    /\ phase = "idle"
    /\ pendingAssign = FALSE
    /\ serverRuntimes = {}
    /\ localLeases = {}
    /\ unrecorded = {}

StartAssign ==
    /\ phase \in {"idle", "sleeping", "reconciled"}
    /\ ~pendingAssign
    /\ Cardinality(serverRuntimes) < MaxRuntimes
    /\ phase' = "assigning"
    /\ pendingAssign' = TRUE
    /\ UNCHANGED <<serverRuntimes, localLeases, unrecorded>>

AssignSucceed ==
    /\ pendingAssign
    /\ \E r \in RuntimeIds \ serverRuntimes :
        /\ serverRuntimes' = serverRuntimes \cup {r}
        /\ unrecorded' = unrecorded \cup {r}
        /\ pendingAssign' = FALSE
        /\ phase' = IF phase = "stopping" THEN "stopping" ELSE "running"
        /\ UNCHANGED localLeases

AssignRetryBusy ==
    /\ phase = "assigning"
    /\ pendingAssign
    /\ UNCHANGED vars

AssignFailStop ==
    /\ pendingAssign
    /\ pendingAssign' = FALSE
    /\ phase' = "stopping"
    /\ UNCHANGED <<serverRuntimes, localLeases, unrecorded>>

RecordLease ==
    /\ phase = "running"
    /\ unrecorded /= {}
    /\ \E r \in unrecorded :
        /\ localLeases' = localLeases \cup {r}
        /\ unrecorded' = unrecorded \ {r}
        /\ UNCHANGED <<phase, pendingAssign, serverRuntimes>>

LaunchAgent ==
    /\ phase = "running"
    /\ unrecorded = {}
    /\ serverRuntimes /= {}
    /\ phase' = "agent"
    /\ UNCHANGED <<pendingAssign, serverRuntimes, localLeases, unrecorded>>

IdleSleep ==
    /\ phase \in {"running", "agent"}
    /\ unrecorded = {}
    /\ serverRuntimes = {}
    /\ phase' = "sleeping"
    /\ UNCHANGED <<pendingAssign, serverRuntimes, localLeases, unrecorded>>

SleepDeleteRuntime ==
    /\ phase \in {"running", "agent"}
    /\ serverRuntimes /= {}
    /\ \E r \in serverRuntimes :
        /\ serverRuntimes' = serverRuntimes \ {r}
        /\ localLeases' = localLeases \ {r}
        /\ unrecorded' = unrecorded \ {r}
        /\ UNCHANGED <<phase, pendingAssign>>

ExitAgentOrError ==
    /\ phase \in {"running", "agent", "sleeping"}
    /\ phase' = "stopping"
    /\ UNCHANGED <<pendingAssign, serverRuntimes, localLeases, unrecorded>>

CancelAssigning ==
    /\ phase = "assigning"
    /\ phase' = "stopping"
    /\ UNCHANGED <<pendingAssign, serverRuntimes, localLeases, unrecorded>>

StopDeleteOne ==
    /\ phase = "stopping"
    /\ ~SkipCancelDelete
    /\ serverRuntimes /= {}
    /\ \E r \in serverRuntimes :
        /\ serverRuntimes' = serverRuntimes \ {r}
        /\ localLeases' = localLeases \ {r}
        /\ unrecorded' = unrecorded \ {r}
        /\ UNCHANGED <<phase, pendingAssign>>

StopFinish ==
    /\ phase = "stopping"
    /\ ~pendingAssign
    /\ (SkipCancelDelete \/ serverRuntimes = {})
    /\ phase' = "done"
    /\ UNCHANGED <<pendingAssign, serverRuntimes, localLeases, unrecorded>>

HardKill ==
    /\ phase \in {"assigning", "running", "agent", "sleeping", "stopping"}
    /\ phase' = "crashed"
    /\ pendingAssign' = FALSE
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
    /\ UNCHANGED pendingAssign

Next ==
    \/ StartAssign
    \/ AssignSucceed
    \/ AssignRetryBusy
    \/ AssignFailStop
    \/ RecordLease
    \/ LaunchAgent
    \/ IdleSleep
    \/ SleepDeleteRuntime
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
