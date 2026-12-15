package humanize

import (
	"context"
	"time"
)

func Delay(ctx context.Context, action Action) {
	// 极速模式（批删评论）：把所有拟人等待压到极短，但仍让出一次调度，
	// 给 Vue 的 click handler / 菜单渲染留一帧。
	if isFast() {
		t := time.NewTimer(fastDelayMs)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
		return
	}

	dist, ok := defaultProvider.Timing()[action]
	if !ok {
		dist = defaultProvider.Timing()[AfterClick]
	}

	t := time.NewTimer(dist.Sample())
	defer t.Stop()

	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
