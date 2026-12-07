package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestQcow2CreateReadGrow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	base := filepath.Join(dir, "root.raw")
	if err := os.WriteFile(base, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(base, 8<<30); err != nil {
		t.Fatal(err)
	}
	layer := filepath.Join(dir, "layer.qcow2")
	if err := createQcow2(layer, base, FormatRaw, 8<<30); err != nil {
		t.Fatal(err)
	}
	top := filepath.Join(dir, "root.qcow2")
	if err := createQcow2(top, layer, FormatQcow2, 20<<30); err != nil {
		t.Fatal(err)
	}
	h, err := readQcow2(top)
	if err != nil {
		t.Fatal(err)
	}
	if h.Size != 20<<30 || h.Backing != layer || h.BackingFmt != FormatQcow2 || h.l1Size != 40 {
		t.Errorf("header %+v", h)
	}
	if err := growQcow2(top, 100<<30); err != nil {
		t.Fatal(err)
	}
	if h, _ = readQcow2(top); h.Size != 100<<30 || h.l1Size != 200 {
		t.Errorf("grown: %+v", h)
	}
	if err := growQcow2(top, 50<<30); err == nil {
		t.Error("shrank")
	}
	if err := growQcow2(top, 5000<<30); err == nil {
		t.Error("grew past its L1 cluster")
	}
	chain, err := DiskChain(top)
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 3 || chain[1].Path != layer || chain[2].Path != base || chain[2].Format != FormatRaw || chain[2].Size != 8<<30 {
		t.Errorf("chain %+v", chain)
	}
	if fi, _ := os.Stat(top); fi.Size() != 4*qcow2Cluster {
		t.Errorf("size %d", fi.Size())
	}
	if _, err := readQcow2(base); err == nil {
		t.Error("a raw file read as qcow2")
	}
}
