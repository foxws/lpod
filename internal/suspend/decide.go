package suspend

import (
	"fmt"
	"time"
)

// Action is what Decide says to do.
type Action string

// The actions.
const (
	// Keep changes nothing.
	Keep Action = "keep"
	// Pause stops the containers Decision names.
	Pause Action = "pause"
	// Wake starts the containers suspend paused again.
	Wake Action = "wake"
	// CheckIdle runs the idle command first, and decides again with its
	// answer.
	CheckIdle Action = "check-idle"
)

// Host is what the decision looks at, which the code around it reads from
// systemd, the visits file and the state file.
type Host struct {
	Now time.Time
	// MainActive says whether the application's main unit is active, and
	// MainSince since when, which gives a grace period after it starts.
	// MainInvocation is its InvocationID, which systemd changes on every
	// start.
	MainActive     bool
	MainSince      time.Time
	MainInvocation string
	// Running are the containers of the settings that run now.
	Running []string
	// Up are the units of the application that keep running, its main one
	// first, and run now: a pause mustn't stop any of them.
	Up []string
	// LastVisit is when the visits file last changed, or the zero time.
	LastVisit time.Time
	// After is how long without a visit counts as quiet.
	After time.Duration
	// HasIdleCommand says the settings have an idle command, and Idle is
	// its answer: nil before it ran, then whether it said there's no work,
	// with its Reason when there is.
	HasIdleCommand bool
	Idle           *bool
	IdleReason     string
	// Paused is what suspend paused, PausedAt when, and PausedInvocation
	// the main unit's InvocationID then.
	Paused           []string
	PausedAt         time.Time
	PausedInvocation string
	// Stuck says why these settings never pause again (State.Stuck).
	Stuck string
}

// Decision is what to do, to which containers, and why.
type Decision struct {
	Action     Action   `json:"action"`
	Containers []string `json:"containers"`
	Reason     string   `json:"reason"`
	// At is when it was made, which Machine.Tick sets, and the state keeps
	// as its LastAt.
	At time.Time `json:"-"`
}

// Decide says what to do now. It's a pure function from what the host looks
// like to what to do, with a test for each rule, after the pattern of
// lerd's idle.Decide (internal/idle/decision.go), without its code. The
// first rule that applies decides:
//
//   - pausing these containers stopped the main unit before: keep;
//   - the main unit isn't active: keep, as the user stopped the
//     application, or it hasn't started;
//   - something is paused, with a visit since, or the main unit restarted
//     since, such as for a redeploy: wake it;
//   - something is paused, without a visit since: keep it paused;
//   - none of the containers runs: keep, as there's nothing to pause, and
//     what the user stopped stays stopped;
//   - a visit, or the main unit's start, is less than After ago: keep;
//   - there's an idle command that hasn't answered: check it;
//   - the idle command says there's work: keep;
//   - otherwise: pause the containers that run.
func Decide(h Host) Decision {
	if h.Stuck != "" {
		return Decision{Action: Keep, Containers: []string{}, Reason: h.Stuck}
	}

	if !h.MainActive {
		return Decision{Action: Keep, Containers: []string{}, Reason: "the application isn't running"}
	}

	if len(h.Paused) > 0 {
		if h.LastVisit.After(h.PausedAt) {
			return Decision{Action: Wake, Containers: h.Paused, Reason: "a visit since they were paused"}
		}

		if h.PausedInvocation != "" && h.MainInvocation != h.PausedInvocation {
			return Decision{Action: Wake, Containers: h.Paused, Reason: "the application restarted since they were paused"}
		}

		return Decision{Action: Keep, Containers: []string{}, Reason: "still quiet"}
	}

	if len(h.Running) == 0 {
		return Decision{Action: Keep, Containers: []string{}, Reason: "none of the containers runs"}
	}

	// The last sign of use is the last visit, or the start, when that's
	// later, so an application isn't paused right after it starts...
	since := h.LastVisit
	if h.MainSince.After(since) {
		since = h.MainSince
	}

	if quiet := h.Now.Sub(since); quiet < h.After {
		if h.LastVisit.Equal(since) && !since.IsZero() {
			return Decision{Action: Keep, Containers: []string{}, Reason: fmt.Sprintf("a visit %s ago", round(quiet))}
		}

		return Decision{Action: Keep, Containers: []string{}, Reason: fmt.Sprintf("started %s ago", round(quiet))}
	}

	if h.HasIdleCommand && h.Idle == nil {
		return Decision{Action: CheckIdle, Containers: []string{}, Reason: "quiet, so the idle command says whether there's work left"}
	}

	if h.HasIdleCommand && !*h.Idle {
		reason := "work in progress"
		if h.IdleReason != "" {
			reason += ": " + h.IdleReason
		}

		return Decision{Action: Keep, Containers: []string{}, Reason: reason}
	}

	return Decision{Action: Pause, Containers: h.Running, Reason: fmt.Sprintf("no visit for %s", round(h.After))}
}

// round is d to the minute, or the second below one.
func round(d time.Duration) time.Duration {
	if d < time.Minute {
		return d.Round(time.Second)
	}

	return d.Round(time.Minute)
}
