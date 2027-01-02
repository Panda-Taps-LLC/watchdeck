# Codex CLI log fixtures

Written by `codex-cli 0.180.0` on 2027-01-02, by `codex exec` in a throwaway project with a throwaway `CODEX_HOME`. The model was a script on `127.0.0.1` that answers the Responses API with fixed tool calls, so no account, key or real conversation is involved.

- `…b78a-78d0…`: six calls. `call_1` was denied by a test hook, `call_3` rewritten by it, `call_4` is a patch, `call_5` failed in Codex's own sandbox.
- `…921f-7a40…`: one session, resumed once.
- `…dcbe-7ff0…` and `…dd0b-7c60…`: a session and the subagent it started (`multi_agent_v2`). The subagent's file begins with a copy of the parent's history, up to ordinal 14.

Edited afterwards: instructions, `world_state` and settings rows and message metadata removed, paths rewritten to `/home/you`.
