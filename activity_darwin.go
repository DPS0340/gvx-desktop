//go:build darwin

package main

import (
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const (
	// Foundation NSActivityOptions constants from <Foundation/NSProcessInfo.h>.
	// NSActivityUserInitiatedAllowingIdleSystemSleep disables macOS App Nap
	// (timer/IO/CPU throttling and background priority demotion when the window
	// is hidden to the menu bar) as well as sudden and automatic termination,
	// while still permitting normal system and display idle sleep.
	nsActivityIdleSystemSleepDisabled              uint64 = 1 << 20
	nsActivityUserInitiatedAllowingIdleSystemSleep uint64 = 0x00FFFFFF &^ nsActivityIdleSystemSleepDisabled

	backgroundActivityReason = "Hosting GVX containers, overlay network, and Docker Engine API"
)

// beginBackgroundActivity acquires a macOS NSProcessInfo activity assertion so
// App Nap does not throttle or suspend the Docker Engine API, WireGuard overlay
// hub, or per-container DNS servers when GVX Desktop is hidden to the menu bar.
func beginBackgroundActivity() func() {
	_, end := startBackgroundActivity()
	return end
}

func startBackgroundActivity() (objc.ID, func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
		return 0, func() {}
	}
	poolClass := objc.GetClass("NSAutoreleasePool")
	procInfoClass := objc.GetClass("NSProcessInfo")
	stringClass := objc.GetClass("NSString")
	if poolClass == 0 || procInfoClass == 0 || stringClass == 0 {
		return 0, func() {}
	}

	selNew := objc.RegisterName("new")
	selAlloc := objc.RegisterName("alloc")
	selRetain := objc.RegisterName("retain")
	selRelease := objc.RegisterName("release")
	selInitWithUTF8 := objc.RegisterName("initWithUTF8String:")
	selProcessInfo := objc.RegisterName("processInfo")
	selBeginActivity := objc.RegisterName("beginActivityWithOptions:reason:")
	selEndActivity := objc.RegisterName("endActivity:")

	pool := objc.ID(poolClass).Send(selNew)
	defer pool.Send(selRelease)

	procInfo := objc.ID(procInfoClass).Send(selProcessInfo)
	if procInfo == 0 {
		return 0, func() {}
	}
	reason := objc.ID(stringClass).Send(selAlloc).Send(selInitWithUTF8, backgroundActivityReason)
	if reason == 0 {
		return 0, func() {}
	}
	defer reason.Send(selRelease)

	token := procInfo.Send(selBeginActivity, nsActivityUserInitiatedAllowingIdleSystemSleep, reason)
	if token == 0 {
		return 0, func() {}
	}
	// beginActivityWithOptions:reason: returns an autoreleased object; retain
	// it before the local autorelease pool drains.
	token.Send(selRetain)

	var once sync.Once
	return token, func() {
		once.Do(func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			endPool := objc.ID(poolClass).Send(selNew)
			defer endPool.Send(selRelease)
			procInfo.Send(selEndActivity, token)
			token.Send(selRelease)
		})
	}
}
