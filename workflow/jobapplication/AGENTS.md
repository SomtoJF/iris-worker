# JobApplicationWorkflow

- Current browser provider: Kernel.
- Kernel starts a telemetry stream per browser session. Captcha events update in-memory session state.
- `DetectCaptcha` reads Kernel telemetry first. If telemetry is unavailable or inconclusive, it falls back to DOM inspection.
- `waitForCaptchaReady` is the durable workflow gate. It polls through `DetectCaptcha`; `solving` waits, `failed`/`visible` stops, clear/none continues.
- `captureSolvedScreenshot` skips Rod's `maybeSolveCaptcha` path for Kernel. Do not add CapSolver/vision solving to the Kernel screenshot path without changing provider behavior intentionally.
- Kernel captcha injection/verification remains available for provider-side solving flows; preserve telemetry state updates.
- When debugging captcha behavior, inspect `DetectCaptcha` activity inputs/outputs and Kernel telemetry code before changing workflow gates.
- Keep workflow functions organized as small helpers. Preserve Temporal replay determinism and activity contracts.
