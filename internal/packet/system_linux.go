package packet

import "context"

func bootID() string                            { return "" }
func WatchPath(context.Context) <-chan struct{} { return nil }
func guardNotification(int) bool                { return false }
