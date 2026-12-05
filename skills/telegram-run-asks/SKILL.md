---
name: telegram-run-asks
description: Publish, verify, reconcile, and withdraw native Telegram run_ask approval cards via `<source>`. Use when sending a --run operator approval ask to Telegram, checking its delivery ledger or native state, reconciling ask_close, or deciding when to fail closed to an exact terminal command.
---

The protocol for native Telegram `run_ask` approval cards.
Bootstrap, grants, and operator bindings live in the bridge source pack.

## Filing and publishing

1. File the native ask first:

   ```sh
   yardr bead ask <bead> "<question>" [--to <person>] --context "<why>" --run "<operation>"
   ```

2. Read the returned ask number, then publish the bound card:

   ```sh
   yardr call <source> run_ask bead=<bead> ask=<ask> \
     conversation=<active-conversation> key=<yard>-run-<bead>-<ask>
   ```

- Use the paired private chat conversation from `yardr thread show <seq>`
  (including the bot-topic id; `topic=` is an alternative — never send to
  General instead). Groups and supergroups are outside v1.
- Pass only `bead`, `ask`, routing (`conversation=` / `topic=`), `key`, and
  optional `silent`.
- Never build approval cards with ordinary `send` buttons. Ordinary
  option/siding asks use yard cards; conversational chat buttons confer no
  native authority.

## Delivery, approval, and weight rules

- `delivered=true` confirms card delivery only, never approval or execution.
  Leave the operator on that card.
- **Routine approval**: one verified tap on the bound card.
- **Weighty approval** (`weighed=true`): requires Approve, then a **DIRECT
  REPLY** to the bound card with the exact ask number within 5 minutes. Unbound
  numbers or single taps with `weighed=true` are never confirmation.
- **Decline** records decline; **Cancel** clears pending weight confirmation
  only.

## Fail-closed list

Point to an exact terminal command instead of `run_ask` for:

- secret, setup, identity, or depot-push asks;
- parameter inputs;
- carried, pack, or crew-add file payloads;
- incomplete or unknown payloads;
- missing transport or refused delivery;
- cards exceeding **3500 visible UTF-16 units** (matching the bridge bindings).

## Delivery ledger, retries, and reconciliation

- Preserve the delivery ledger: identical calls return the saved receipt.
- Retry **only** `transport_unavailable_not_sent` with `failure_kind=transient`.
- Definitive refusal stays refused.
- `ambiguous_delivery_requires_manual_reconciliation` or lost responses require
  reconciliation — never a new key or a blind resend.
- Reconcile via:

  ```sh
  yardr call <source> ask_close ask_key=<yard>-run-<bead>-<ask> decision=refresh
  ```

  (or pass `message_id=`).
- To withdraw an ask:

  ```sh
  yardr bead ask --take-back <bead> <ask> "<reason>"
  ```

  then reconcile with `ask_close`.

## Settlement reporting states

Verify native state with `yardr bead show <bead>` before reporting outcomes,
explicitly distinguishing:

1. **Approval recorded**
2. **Pending execution** (with the pending reason)
3. **Failure**
4. **Verified success**
