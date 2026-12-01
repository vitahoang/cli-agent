# 2. Permission modes follow each backend's native modes

**Context.** Backends expose different approval/sandbox models. A unified set (manual/edit/plan/auto) was proposed.

**Decision.** The user decided: "permission mode theo từng công cụ thực sự hỗ trợ" — modes are per backend, under the backend's own names; `Shift+Tab` cycles only what the active backend supports.

**Consequences.** Each backend adapter declares its mode list, default mode and flag mapping. The marker shows the native name. Switching backend resets to that backend's default mode (builder's call, see spec).
