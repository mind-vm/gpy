package gpy

// PIDs lists the worker processes of a pool.
func (p *Pool) PIDs() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []int
	for w := range p.all {
		out = append(out, w.cmd.Process.Pid)
	}
	return out
}

// HardenWorker restricts the current process like a worker.
var HardenWorker = hardenWorker
