package fork

import (
	"context"
	"errors"
	"io"
)

// LocalHost names this host in the messages of Local (Place.Host).
const LocalHost = "this host"

// errReceiverGone ends a write to a receive that ended.
var errReceiverGone = errors.New("the receiving end is gone")

// Local copies the project of m on this host: Send and Receive joined in
// this process, so a copy beside the source has the checks, the journal and
// the commit of one to another host. trees, onPlan and progress are Send's,
// version and place are Receive's. A ctx that ends stops it, nothing changed.
func Local(ctx context.Context, m *Manifest, trees map[string]string, version string, place func(*Manifest) (*Place, error), onPlan func(Reply), progress func(int64)) (Reply, error) {
	toTarget, fromSource := io.Pipe()
	toSource, fromTarget := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := Receive(toTarget, fromTarget, version, place)
		toTarget.CloseWithError(errReceiverGone) // a write blocked on it ends
		fromTarget.Close()
		done <- err
	}()
	r, err := Send(toSource, localOut{ctxWriter{ctx, fromSource}, fromSource}, m, LocalHost, trees, onPlan, progress)
	fromSource.Close()
	toSource.Close()
	rerr := <-done
	if err == nil {
		return r, nil
	}
	if cerr := ctx.Err(); cerr != nil {
		return r, cerr
	}
	var broke *BrokeError
	if errors.As(err, &broke) && rerr != nil {
		return r, rerr // no connection here: what the receive says
	}
	return r, err
}

// localOut is the pipe to the receive, which Send closes when it stops.
type localOut struct {
	ctxWriter
	io.Closer
}
