package engine

// Owner: workstream B. Canonical Linux POSIX signal parsing for Docker Engine API
// endpoints (/containers/{id}/kill, /containers/{id}/stop, StopSignal).
//
// All GVX Desktop container guests run Linux, so numeric signal values and
// signal names follow Linux signal numbers regardless of host OS (avoiding
// macOS vs Linux mismatches like SIGSTOP=17/19, SIGCONT=19/18, SIGUSR1=30/10).

import (
	"strconv"
	"strings"
	"syscall"
)

const (
	linuxSIGHUP    syscall.Signal = 1
	linuxSIGINT    syscall.Signal = 2
	linuxSIGQUIT   syscall.Signal = 3
	linuxSIGILL    syscall.Signal = 4
	linuxSIGTRAP   syscall.Signal = 5
	linuxSIGABRT   syscall.Signal = 6
	linuxSIGBUS    syscall.Signal = 7
	linuxSIGFPE    syscall.Signal = 8
	linuxSIGKILL   syscall.Signal = 9
	linuxSIGUSR1   syscall.Signal = 10
	linuxSIGSEGV   syscall.Signal = 11
	linuxSIGUSR2   syscall.Signal = 12
	linuxSIGPIPE   syscall.Signal = 13
	linuxSIGALRM   syscall.Signal = 14
	linuxSIGTERM   syscall.Signal = 15
	linuxSIGSTKFLT syscall.Signal = 16
	linuxSIGCHLD   syscall.Signal = 17
	linuxSIGCONT   syscall.Signal = 18
	linuxSIGSTOP   syscall.Signal = 19
	linuxSIGTSTP   syscall.Signal = 20
	linuxSIGTTIN   syscall.Signal = 21
	linuxSIGTTOU   syscall.Signal = 22
	linuxSIGURG    syscall.Signal = 23
	linuxSIGXCPU   syscall.Signal = 24
	linuxSIGXFSZ   syscall.Signal = 25
	linuxSIGVTALRM syscall.Signal = 26
	linuxSIGPROF   syscall.Signal = 27
	linuxSIGWINCH  syscall.Signal = 28
	linuxSIGIO     syscall.Signal = 29
	linuxSIGPWR    syscall.Signal = 30
	linuxSIGSYS    syscall.Signal = 31
	linuxSIGRTMIN  syscall.Signal = 34
	linuxSIGRTMAX  syscall.Signal = 64
)

var linuxSignalNumbers = map[string]syscall.Signal{
	"HUP":    linuxSIGHUP,
	"INT":    linuxSIGINT,
	"QUIT":   linuxSIGQUIT,
	"ILL":    linuxSIGILL,
	"TRAP":   linuxSIGTRAP,
	"ABRT":   linuxSIGABRT,
	"IOT":    linuxSIGABRT,
	"BUS":    linuxSIGBUS,
	"FPE":    linuxSIGFPE,
	"KILL":   linuxSIGKILL,
	"USR1":   linuxSIGUSR1,
	"SEGV":   linuxSIGSEGV,
	"USR2":   linuxSIGUSR2,
	"PIPE":   linuxSIGPIPE,
	"ALRM":   linuxSIGALRM,
	"TERM":   linuxSIGTERM,
	"STKFLT": linuxSIGSTKFLT,
	"CHLD":   linuxSIGCHLD,
	"CLD":    linuxSIGCHLD,
	"CONT":   linuxSIGCONT,
	"STOP":   linuxSIGSTOP,
	"TSTP":   linuxSIGTSTP,
	"TTIN":   linuxSIGTTIN,
	"TTOU":   linuxSIGTTOU,
	"URG":    linuxSIGURG,
	"XCPU":   linuxSIGXCPU,
	"XFSZ":   linuxSIGXFSZ,
	"VTALRM": linuxSIGVTALRM,
	"PROF":   linuxSIGPROF,
	"WINCH":  linuxSIGWINCH,
	"IO":     linuxSIGIO,
	"POLL":   linuxSIGIO,
	"PWR":    linuxSIGPWR,
	"SYS":    linuxSIGSYS,
	"RTMIN":  linuxSIGRTMIN,
	"RTMAX":  linuxSIGRTMAX,
}

var linuxSignalNames = map[syscall.Signal]string{
	linuxSIGHUP:    "SIGHUP",
	linuxSIGINT:    "SIGINT",
	linuxSIGQUIT:   "SIGQUIT",
	linuxSIGILL:    "SIGILL",
	linuxSIGTRAP:   "SIGTRAP",
	linuxSIGABRT:   "SIGABRT",
	linuxSIGBUS:    "SIGBUS",
	linuxSIGFPE:    "SIGFPE",
	linuxSIGKILL:   "SIGKILL",
	linuxSIGUSR1:   "SIGUSR1",
	linuxSIGSEGV:   "SIGSEGV",
	linuxSIGUSR2:   "SIGUSR2",
	linuxSIGPIPE:   "SIGPIPE",
	linuxSIGALRM:   "SIGALRM",
	linuxSIGTERM:   "SIGTERM",
	linuxSIGSTKFLT: "SIGSTKFLT",
	linuxSIGCHLD:   "SIGCHLD",
	linuxSIGCONT:   "SIGCONT",
	linuxSIGSTOP:   "SIGSTOP",
	linuxSIGTSTP:   "SIGTSTP",
	linuxSIGTTIN:   "SIGTTIN",
	linuxSIGTTOU:   "SIGTTOU",
	linuxSIGURG:    "SIGURG",
	linuxSIGXCPU:   "SIGXCPU",
	linuxSIGXFSZ:   "SIGXFSZ",
	linuxSIGVTALRM: "SIGVTALRM",
	linuxSIGPROF:   "SIGPROF",
	linuxSIGWINCH:  "SIGWINCH",
	linuxSIGIO:     "SIGIO",
	linuxSIGPWR:    "SIGPWR",
	linuxSIGSYS:    "SIGSYS",
	linuxSIGRTMIN:  "SIGRTMIN",
	linuxSIGRTMAX:  "SIGRTMAX",
}

func parseSignal(raw string) (syscall.Signal, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return linuxSIGKILL, nil
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n <= 0 || n > 64 {
			return 0, errInvalid("Invalid signal: %s", raw)
		}
		return syscall.Signal(n), nil
	}
	name := strings.ToUpper(s)
	name = strings.TrimPrefix(name, "SIG")
	if sig, ok := linuxSignalNumbers[name]; ok {
		return sig, nil
	}
	if rest, ok := strings.CutPrefix(name, "RTMIN+"); ok {
		if offset, err := strconv.Atoi(rest); err == nil && offset >= 0 {
			n := int(linuxSIGRTMIN) + offset
			if n <= int(linuxSIGRTMAX) {
				return syscall.Signal(n), nil
			}
		}
	}
	if rest, ok := strings.CutPrefix(name, "RTMAX-"); ok {
		if offset, err := strconv.Atoi(rest); err == nil && offset >= 0 {
			n := int(linuxSIGRTMAX) - offset
			if n >= int(linuxSIGRTMIN) {
				return syscall.Signal(n), nil
			}
		}
	}
	return 0, errInvalid("Invalid signal: %s", raw)
}

// signalName returns the canonical Linux POSIX signal name (e.g. "SIGTERM",
// "SIGRTMIN+3") for guest delivery via rungv kill, avoiding host-vs-Linux
// signal number mismatches (such as SIGUSR1/SIGSTOP/SIGCONT on macOS vs Linux).
func signalName(sig syscall.Signal) string {
	if name, ok := linuxSignalNames[sig]; ok {
		return name
	}
	if sig > linuxSIGRTMIN && sig < linuxSIGRTMAX {
		return "SIGRTMIN+" + strconv.Itoa(int(sig-linuxSIGRTMIN))
	}
	return strconv.Itoa(int(sig))
}
