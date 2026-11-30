//go:build !unix

package plugin

import "context"

func (r *PluginReconciler) startSignalRelay(context.Context) func() {
	return func() {}
}
