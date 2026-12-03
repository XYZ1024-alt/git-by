package probe

import (
	"bytes"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	darwinKinfoProcSize  = 648
	darwinOffStartSec    = 0
	darwinOffStartUsec   = 8
	darwinOffPID         = 40
	darwinOffComm        = 243
	darwinCommLen        = 17
	darwinOffPPID        = 560
	darwinMaxProcArgsCnt = 4096
)

// parseLinuxProcStat parses /proc/<pid>/stat using LastIndexByte(')') so spaces
// or parentheses inside comm cannot corrupt field offsets.
func parseLinuxProcStat(raw string, clockTicksPerSec int64) (comm string, ppid int, startTimeNano int64, ok bool) {
	openIdx := strings.IndexByte(raw, '(')
	closeIdx := strings.LastIndexByte(raw, ')')
	if openIdx < 0 || closeIdx <= openIdx {
		return "", 0, 0, false
	}
	comm = raw[openIdx+1 : closeIdx]
	fields := strings.Fields(raw[closeIdx+1:])
	// After "(comm)", fields[0] is field 3 (state), fields[1] is field 4 (ppid),
	// and fields[19] is field 22 (starttime in clock ticks since boot).
	if len(fields) < 20 {
		return "", 0, 0, false
	}
	parsedPPID, err := strconv.Atoi(fields[1])
	if err != nil {
		return "", 0, 0, false
	}
	startTicks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return comm, parsedPPID, 0, true
	}
	hz := clockTicksPerSec
	if hz <= 0 {
		hz = 100
	}
	nsPerTick := uint64(time.Second) / uint64(hz)
	if nsPerTick == 0 {
		nsPerTick = 1
	}
	if startTicks > uint64(math.MaxInt64)/nsPerTick {
		startTimeNano = math.MaxInt64
	} else {
		startTimeNano = int64(startTicks * nsPerTick)
	}
	return comm, parsedPPID, startTimeNano, true
}

// parseNulSeparatedArgs splits a NUL-delimited /proc/<pid>/cmdline buffer.
func parseNulSeparatedArgs(data []byte) []string {
	data = bytes.TrimRight(data, "\x00")
	if len(data) == 0 {
		return nil
	}
	parts := bytes.Split(data, []byte{0})
	args := make([]string, 0, len(parts))
	for _, p := range parts {
		args = append(args, string(p))
	}
	return args
}

// parseDarwinKinfoProc extracts pid, ppid, comm, and start time from a 64-bit
// Darwin struct kinfo_proc buffer (identical LP64 layout on amd64 and arm64).
func parseDarwinKinfoProc(buf []byte) (pid int, ppid int, comm string, startTimeNano int64, ok bool) {
	if len(buf) < darwinKinfoProcSize {
		return 0, 0, "", 0, false
	}
	tvSec := int64(binary.LittleEndian.Uint64(buf[darwinOffStartSec : darwinOffStartSec+8]))
	tvUsec := int32(binary.LittleEndian.Uint32(buf[darwinOffStartUsec : darwinOffStartUsec+4]))
	pid = int(int32(binary.LittleEndian.Uint32(buf[darwinOffPID : darwinOffPID+4])))
	ppid = int(int32(binary.LittleEndian.Uint32(buf[darwinOffPPID : darwinOffPPID+4])))

	commBytes := buf[darwinOffComm : darwinOffComm+darwinCommLen]
	if nul := bytes.IndexByte(commBytes, 0); nul >= 0 {
		commBytes = commBytes[:nul]
	}
	comm = string(commBytes)

	if tvSec > 0 || tvUsec > 0 {
		startTimeNano = tvSec*int64(time.Second) + int64(tvUsec)*int64(time.Microsecond)
	}
	return pid, ppid, comm, startTimeNano, true
}

// parseDarwinProcArgs2 parses a KERN_PROCARGS2 sysctl buffer into exec_path and
// up to argc command-line arguments, stopping strictly before envp.
func parseDarwinProcArgs2(buf []byte) (exe string, args []string) {
	if len(buf) < 4 {
		return "", nil
	}
	argc := int(int32(binary.LittleEndian.Uint32(buf[:4])))
	if argc < 0 || argc > darwinMaxProcArgsCnt {
		return "", nil
	}
	pos := 4
	nul := bytes.IndexByte(buf[pos:], 0)
	if nul < 0 {
		return "", nil
	}
	exe = string(buf[pos : pos+nul])
	pos += nul

	// Skip NUL alignment padding between exec_path and argv[0].
	for pos < len(buf) && buf[pos] == 0 {
		pos++
	}
	if argc == 0 || pos >= len(buf) {
		return exe, nil
	}

	args = make([]string, 0, argc)
	for len(args) < argc && pos < len(buf) {
		rel := bytes.IndexByte(buf[pos:], 0)
		if rel < 0 {
			args = append(args, string(buf[pos:]))
			break
		}
		args = append(args, string(buf[pos:pos+rel]))
		pos += rel + 1
	}
	return exe, args
}

// splitWindowsCommandLine splits a Windows command line following MSVCRT
// CommandLineToArgvW quoting and backslash rules.
func splitWindowsCommandLine(cmdLine string) []string {
	var args []string
	n := len(cmdLine)
	i := 0
	for i < n {
		for i < n && (cmdLine[i] == ' ' || cmdLine[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		var b strings.Builder
		inQuotes := false
		for i < n {
			c := cmdLine[i]
			if !inQuotes && (c == ' ' || c == '\t') {
				break
			}
			if c == '\\' {
				bs := 0
				for i < n && cmdLine[i] == '\\' {
					bs++
					i++
				}
				if i < n && cmdLine[i] == '"' {
					for k := 0; k < bs/2; k++ {
						b.WriteByte('\\')
					}
					if bs%2 == 1 {
						b.WriteByte('"')
					} else {
						inQuotes = !inQuotes
					}
					i++
				} else {
					for k := 0; k < bs; k++ {
						b.WriteByte('\\')
					}
				}
				continue
			}
			if c == '"' {
				if inQuotes && i+1 < n && cmdLine[i+1] == '"' {
					b.WriteByte('"')
					i += 2
					continue
				}
				inQuotes = !inQuotes
				i++
				continue
			}
			b.WriteByte(c)
			i++
		}
		args = append(args, b.String())
	}
	return args
}
