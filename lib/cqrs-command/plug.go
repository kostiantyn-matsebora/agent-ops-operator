package command

// Use plugs an async transport into the processor — the extension point a
// backend wrapper calls. It replaces the transport; a nil transport leaves the
// processor sync-only. Configuring it is fluent (see Plug); usage code never
// calls Bind itself.
func (p *Processor) Use(t Transport) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.transport = t
}

// Plug begins fluent configuration plugging an async transport into proc —
// the extension-method form: the processor is the receiver, the library does
// the wiring. Usage:
//
//	command.Plug(proc).Transport(t).Lane(command.QueueConversation).Apply()
//
// Apply binds the transport to the lane and plugs it in; the queue name never
// appears in usage code as a raw string, and Bind never runs there.
func Plug(proc *Processor) *PlugBuilder { return &PlugBuilder{proc: proc} }

// PlugBuilder is the fluent plug configuration.
type PlugBuilder struct {
	proc *Processor
	t    Transport
	lane Queue
}

// Transport sets the async transport to plug in.
func (b *PlugBuilder) Transport(t Transport) *PlugBuilder { b.t = t; return b }

// Lane sets the queue the processor's commands travel on.
func (b *PlugBuilder) Lane(l Queue) *PlugBuilder { b.lane = l; return b }

// Apply binds the transport to the lane and plugs it into the processor. A nil
// transport leaves the processor sync-only.
func (b *PlugBuilder) Apply() {
	if b.t != nil {
		b.proc.Use(Bind(b.t, b.lane))
	}
}
