package settings

import (
	"cmp"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// gpuWhy is why s's gpu cannot be native on h, "" if it can: a container
// backend, a host without a GPU for it (Host.NoGPU), an emulated machine.
func (s *Settings) gpuWhy(h Host) string {
	switch {
	case engine.CapsOf(s.Backend).Kind != engine.KindVM:
		return "only with backend " + engine.BackendVM + ", " + s.Backend + " is a container"
	case h.NoGPU != "":
		return h.NoGPU
	case s.Emulated():
		return "no GPU in an emulated " + s.MachineArch() + " machine"
	}
	return ""
}

// gpuRow is the form's gpu row (advanced): off or native, as arch hidden
// on a container unless set before; locked off with the reason where
// native cannot be, unusable when it was set there. Off takes out the
// features that need it (desktop-gpu) and the GPU memory budget.
func gpuRow(s *Settings, h Host) ui.Row {
	modes := engine.GPUModes
	idx := func() int {
		if s.GPU == "" {
			return 0
		}
		return 1
	}
	return ui.Row{
		Label: "gpu", Value: func() string { return modes[idx()] },
		Note:   func() string { return pick(s.GPU != "", "the host's AMD GPU, for desktop-gpu", "none") },
		Values: func() []string { return modes },
		Move: func(d int) {
			if modes[stop(idx(), d, len(modes))] == engine.GPUOff {
				s.GPU, s.GPUMemMiB = "", 0
				s.dropMisfitFeatures(h)
				return
			}
			s.GPU = engine.GPUNative
		},
		Ends: func() (bool, bool) { return at(idx(), len(modes)) },
		Locked: func() string {
			if s.GPU == "" {
				return s.gpuWhy(h)
			}
			return ""
		},
		Unusable: func() string {
			if s.GPU == "" {
				return ""
			}
			if why := s.gpuWhy(h); why != "" {
				return "gpu " + s.GPU + ": " + why + " (take gpu off)"
			}
			return ""
		},
		Hidden: func() bool { return engine.CapsOf(s.Backend).Kind != engine.KindVM && s.GPU == "" },
	}
}

// gpuMemRow is the form's gpu memory row, below gpu while it is native:
// the most GPU memory the machine may take, in GiB steps (512 MiB below
// 2 GiB) up to the host's memory, from the default (a quarter of the
// host's), which is saved as none and shown as default.
func gpuMemRow(s *Settings, h Host) ui.Row {
	def := engine.GPUMemDefaultMiB(h.MemMiB)
	most := cmp.Or(MemCap(h), 1024*1024)
	cur := func() int { return cmp.Or(s.GPUMemMiB, def) }
	return ui.Row{
		Label: "gpu memory",
		Value: func() string {
			if s.GPUMemMiB == 0 {
				return "default"
			}
			return FormatMem(s.GPUMemMiB)
		},
		Note: func() string {
			if s.GPUMemMiB == 0 {
				return FormatMem(def) + ", a quarter of the host's"
			}
			return "the most the GPU may take"
		},
		Values: func() []string { return []string{"default", FormatMem(1536), FormatMem(most)} },
		Move: func(d int) {
			d = cmp.Or(d, 1)
			step := 1024
			if m := cur(); m < 2048 || (d < 0 && m == 2048) {
				step = 512
			}
			m := min(max(next(cur(), step, d), engine.GPUMemMinMiB), most)
			s.GPUMemMiB = m
			if m == def {
				s.GPUMemMiB = 0
			}
		},
		Ends:   func() (bool, bool) { return cur() <= engine.GPUMemMinMiB, cur() >= most },
		Hidden: func() bool { return s.GPU == "" },
	}
}

// gpuChanges are advancedChanges' entries of gpu and gpu memory.
func gpuChanges(s *Settings) []string {
	if s.GPU == "" {
		return nil
	}
	cs := []string{"gpu " + s.GPU}
	if s.GPUMemMiB > 0 {
		cs = append(cs, "gpu memory "+FormatMem(s.GPUMemMiB))
	}
	return cs
}
