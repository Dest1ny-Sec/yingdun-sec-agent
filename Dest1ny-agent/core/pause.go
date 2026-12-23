package core

// Pause requests a checkpointed scheduling yield, never successful completion.
type Pause struct{ Reason string }

func (p *Pause) Error() string  { return "task paused: " + p.Reason }
func (p *Pause) NoReplay() bool { return true }
