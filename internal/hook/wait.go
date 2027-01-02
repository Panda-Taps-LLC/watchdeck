package hook

import "github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"

// The events that say a session waits for the person (DESIGN section 35).
const (
	EventPermissionRequest = "PermissionRequest"
	EventNotification      = "Notification" // registered for permission_prompt alone
	EventStop              = "Stop"
	EventStopFailure       = "StopFailure"

	notePermission = "permission_prompt"
	taskShell      = "shell"
	taskRunning    = "running"
)

func asker(in Input) lifecycle.Asker {
	return lifecycle.Asker{SessionID: in.SessionID, AgentID: in.AgentID}
}

// recordWait records what the session now waits for. Of the event it keeps
// the kind of wait and, for a permission, the tool's name.
func recordWait(in Input, env Env) {
	st := env.Lifecycle
	wait := func(kind string) {
		_ = st.Wait(asker(in), in.TranscriptPath, in.Cwd, kind, in.ToolName)
	}
	switch in.HookEventName {
	case EventPermissionRequest:
		switch in.ToolName {
		case "AskUserQuestion":
			wait(lifecycle.WaitQuestion)
		case "ExitPlanMode":
			wait(lifecycle.WaitPlan)
		default:
			wait(lifecycle.WaitPermission)
		}
	case EventNotification:
		// Sent once a prompt has been open for some seconds (6 to 12, seen
		// with 2.1.358) without a key press. It mends a wait that the answer
		// to another prompt of the same message ended too early.
		if in.NoteType == notePermission && !st.Prompted(in.SessionID) {
			wait(lifecycle.WaitPermission)
		}
	case EventStop:
		if in.AgentID != "" {
			return
		}
		var agents []string
		for _, b := range in.Background {
			// A shell (a dev server, often) leaves the next move to the
			// person; anything else brings Claude back by itself.
			if b.Status == taskRunning && b.Type != taskShell {
				agents = append(agents, b.ID)
			}
		}
		if in.Background != nil {
			st.ResumeAgents(in.SessionID, agents)
		}
		if len(agents) > 0 {
			st.Resume(asker(in))
			return
		}
		wait(lifecycle.WaitInstruction)
	case EventStopFailure:
		if in.AgentID == "" {
			wait(lifecycle.WaitError)
		}
	}
}
