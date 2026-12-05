------------------------------ MODULE Reconcile ------------------------------
\* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
\* SPDX-License-Identifier: MIT
EXTENDS Naturals, FiniteSets
CONSTANTS Keys, MaxRev, MaxTime, MaxCrashes
ASSUME /\ IsFiniteSet(Keys) /\ Keys # {}
       /\ MaxRev \in Nat /\ MaxTime \in Nat \ {0} /\ MaxCrashes \in Nat

\* A revision stands for a distinguishable desired state. Each key is one
\* execution-lock domain and may cover multiple dependent resources.
VARIABLES db, runner, crashes
vars == <<db, runner, crashes>>
Idle == [phase |-> "idle", target |-> 0, sample |-> 0]
Init ==
  /\ db = [k \in Keys |-> [rev |-> 0, ack |-> 0, seen |-> 0, stamp |-> 0,
                          performed |-> 0, applied |-> 0, due |-> FALSE, interrupt |-> FALSE]]
  /\ runner = [k \in Keys |-> Idle]
  /\ crashes = 0

\* Operator argument ks permits one atomic desired-state transaction across keys.
Change(ks, urgent) ==
  /\ ks # {} /\ \A k \in ks : db[k].rev < MaxRev
  /\ db' = [k \in Keys |-> IF k \in ks THEN
          [db[k] EXCEPT !.rev = @ + 1,
                        !.interrupt = @ \/ (urgent /\ runner[k] # Idle)]
          ELSE db[k]]
  /\ UNCHANGED <<runner, crashes>>

Tick(k) ==
  /\ ~db[k].due /\ db' = [db EXCEPT ![k].due = TRUE]
  /\ UNCHANGED <<runner, crashes>>

\* External drift can happen after observation, including just before ACK.
Drift(k) ==
  /\ db[k].applied # 0
  /\ db' = [db EXCEPT ![k].applied = 0]
  /\ UNCHANGED <<runner, crashes>>

Pending(k) == db[k].due \/ db[k].ack < db[k].rev
Claim(k) ==
  /\ runner[k] = Idle /\ Pending(k)
  /\ runner' = [runner EXCEPT ![k] = [phase |-> "wait", target |-> db[k].rev, sample |-> 0]]
  /\ UNCHANGED <<db, crashes>>

\* "wait" is an interruptible wait before a safe side-effect boundary.
\* A committed interrupt also invalidates a result waiting to be ACKed.
Retarget(k) ==
  /\ runner[k] # Idle /\ db[k].interrupt
  /\ runner' = [runner EXCEPT ![k] = [phase |-> "wait", target |-> db[k].rev, sample |-> 0]]
  /\ db' = [db EXCEPT ![k].interrupt = FALSE]
  /\ UNCHANGED crashes

Checkpoint(k) ==
  /\ runner[k].phase = "wait" /\ ~db[k].interrupt
  /\ LET sample == IF db[k].performed < runner[k].target
                   THEN runner[k].target ELSE db[k].applied
     IN /\ db' = [db EXCEPT ![k].applied = sample, ![k].performed = runner[k].target]
        /\ runner' = [runner EXCEPT ![k].phase = "observed", ![k].sample = sample]
  /\ UNCHANGED crashes

Ack(k) ==
  /\ runner[k].phase = "observed" /\ ~db[k].interrupt
  /\ runner[k].target = db[k].rev
  /\ db' = [db EXCEPT ![k].seen = runner[k].sample,
           ![k].ack = runner[k].target, ![k].due = FALSE,
           ![k].stamp = IF @ < MaxTime THEN @ + 1 ELSE @]
  /\ runner' = [runner EXCEPT ![k] = Idle]
  /\ UNCHANGED crashes

Superseded(k) ==
  /\ runner[k].phase = "observed" /\ runner[k].target < db[k].rev
  /\ ~db[k].interrupt
  /\ runner' = [runner EXCEPT ![k] = Idle]
  /\ UNCHANGED <<db, crashes>>

Crash ==
  /\ crashes < MaxCrashes /\ crashes' = crashes + 1
  /\ runner' = [k \in Keys |-> Idle]
  /\ db' = [k \in Keys |-> [db[k] EXCEPT !.interrupt = FALSE]]

\* A single read transaction returns this entire value. Reads are stuttering
\* steps, enabled even when every key has a runner.
Snapshot == [k \in Keys |-> [desired |-> db[k].rev, observed |-> db[k].seen,
                             completed |-> db[k].stamp]]
Ps(result) == /\ result = Snapshot /\ UNCHANGED vars
Work(k) == Claim(k) \/ Retarget(k) \/ Checkpoint(k) \/ Ack(k) \/ Superseded(k)
Next == Ps(Snapshot) \/ Crash
        \/ (\E k \in Keys : Tick(k) \/ Drift(k) \/ Work(k))
        \/ (\E ks \in SUBSET Keys, urgent \in BOOLEAN : Change(ks, urgent))
Spec == Init /\ [][Next]_vars /\ \A k \in Keys : (WF_vars(Work(k)) /\ WF_vars(Tick(k)))

Consistent == \A k \in Keys :
  /\ db[k].seen \in 0..db[k].ack
  /\ db[k].ack <= db[k].performed /\ db[k].performed <= db[k].rev
  /\ db[k].ack <= db[k].rev /\ db[k].applied \in 0..MaxRev /\ db[k].applied <= db[k].rev
  /\ db[k].rev \in 0..MaxRev /\ db[k].stamp \in 0..MaxTime
  /\ (db[k].interrupt => runner[k] # Idle)
  /\ (runner[k] # Idle => /\ db[k].ack <= runner[k].target
                           /\ runner[k].target <= db[k].rev)
\* A continued stream of reads cannot starve any requested revision or tick.
Served == \A k \in Keys, r \in 1..MaxRev :
            (db[k].rev >= r) ~> (db[k].ack >= r)
Checked == \A k \in Keys : db[k].due ~> ~db[k].due
Observed == \A k \in Keys, value \in 0..MaxRev :
              (<>[](db[k].applied = value)) => (<>[](db[k].seen = value))
=============================================================================
