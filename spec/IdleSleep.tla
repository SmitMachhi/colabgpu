---- MODULE IdleSleep ----
EXTENDS Integers

CONSTANTS MaxReqs, SplitCheckSleep, HealthResetsClock

VARIABLES state, checkedWarm, inFlight, idleElapsed, forwardedWhileSleeping, bgResetIdle

vars == <<state, checkedWarm, inFlight, idleElapsed, forwardedWhileSleeping, bgResetIdle>>

TypeOK ==
    /\ state \in {"warm", "sleep_checking", "sleeping"}
    /\ checkedWarm \in 0..MaxReqs
    /\ inFlight \in 0..MaxReqs
    /\ idleElapsed \in BOOLEAN
    /\ forwardedWhileSleeping \in BOOLEAN
    /\ bgResetIdle \in BOOLEAN

Init ==
    /\ state = "warm"
    /\ checkedWarm = 0
    /\ inFlight = 0
    /\ idleElapsed = FALSE
    /\ forwardedWhileSleeping = FALSE
    /\ bgResetIdle = FALSE

AdvanceIdle ==
    /\ state = "warm"
    /\ inFlight = 0
    /\ ~idleElapsed
    /\ idleElapsed' = TRUE
    /\ UNCHANGED <<state, checkedWarm, inFlight, forwardedWhileSleeping, bgResetIdle>>

StartReqAtomic ==
    /\ ~SplitCheckSleep
    /\ state /= "sleeping"
    /\ inFlight < MaxReqs
    /\ inFlight' = inFlight + 1
    /\ idleElapsed' = FALSE
    /\ UNCHANGED <<state, checkedWarm, forwardedWhileSleeping, bgResetIdle>>

CheckReqSplit ==
    /\ SplitCheckSleep
    /\ state /= "sleeping"
    /\ checkedWarm + inFlight < MaxReqs
    /\ checkedWarm' = checkedWarm + 1
    /\ UNCHANGED <<state, inFlight, idleElapsed, forwardedWhileSleeping, bgResetIdle>>

ForwardReqSplit ==
    /\ SplitCheckSleep
    /\ checkedWarm > 0
    /\ checkedWarm' = checkedWarm - 1
    /\ IF state = "sleeping"
       THEN /\ forwardedWhileSleeping' = TRUE
            /\ UNCHANGED <<state, inFlight, idleElapsed, bgResetIdle>>
       ELSE /\ inFlight' = inFlight + 1
            /\ idleElapsed' = FALSE
            /\ UNCHANGED <<state, forwardedWhileSleeping, bgResetIdle>>

EndReq ==
    /\ inFlight > 0
    /\ inFlight' = inFlight - 1
    /\ idleElapsed' = FALSE
    /\ UNCHANGED <<state, checkedWarm, forwardedWhileSleeping, bgResetIdle>>

BackgroundPoll ==
    /\ IF HealthResetsClock /\ idleElapsed
       THEN /\ idleElapsed' = FALSE
            /\ bgResetIdle' = TRUE
       ELSE UNCHANGED <<idleElapsed, bgResetIdle>>
    /\ UNCHANGED <<state, checkedWarm, inFlight, forwardedWhileSleeping>>

IdleSleepAtomic ==
    /\ ~SplitCheckSleep
    /\ state = "warm"
    /\ inFlight = 0
    /\ idleElapsed
    /\ state' = "sleeping"
    /\ UNCHANGED <<checkedWarm, inFlight, idleElapsed, forwardedWhileSleeping, bgResetIdle>>

IdleCheckSplit ==
    /\ SplitCheckSleep
    /\ state = "warm"
    /\ inFlight = 0
    /\ idleElapsed
    /\ state' = "sleep_checking"
    /\ UNCHANGED <<checkedWarm, inFlight, idleElapsed, forwardedWhileSleeping, bgResetIdle>>

IdleCommitSplit ==
    /\ SplitCheckSleep
    /\ state = "sleep_checking"
    /\ state' = "sleeping"
    /\ UNCHANGED <<checkedWarm, inFlight, idleElapsed, forwardedWhileSleeping, bgResetIdle>>

Wake ==
    /\ state = "sleeping"
    /\ state' = "warm"
    /\ idleElapsed' = FALSE
    /\ UNCHANGED <<checkedWarm, inFlight, forwardedWhileSleeping, bgResetIdle>>

Next ==
    \/ AdvanceIdle
    \/ StartReqAtomic
    \/ CheckReqSplit
    \/ ForwardReqSplit
    \/ EndReq
    \/ BackgroundPoll
    \/ IdleSleepAtomic
    \/ IdleCheckSplit
    \/ IdleCommitSplit
    \/ Wake

NoSleepWhileInFlight == ~(state = "sleeping" /\ inFlight > 0)
NoForwardAfterSleep == ~forwardedWhileSleeping
BackgroundNeverResetsIdle == ~bgResetIdle

====
