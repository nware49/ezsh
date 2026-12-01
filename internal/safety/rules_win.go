package safety

import (
	"encoding/base64"
	"strings"
	"unicode/utf16"

	"github.com/nware49/ezsh/internal/env"
)

// cmdBuiltinRules handles cmd.exe internal commands.
func cmdBuiltinRules(r *rc) bool {
	c, args := r.c, r.c.Args
	switch c.Name {
	case "dir", "type", "echo", "ver", "vol", "cls", "title", "color", "rem", "pause", "goto", "shift", "exit", "break", "verify", "help", "where", "more", "sort", "findstr", "find", "tree", "fc", "comp", "endlocal", "setlocal", "popd", "pushd", "cd", "chdir", "prompt", "doskey", "chcp", "call":
		switch c.Name {
		case "sort":
			if cmdSwitch(args, "o", "output") {
				return r.medium("modifies.write", "writes sorted output to a file")
			}
		case "call":
			if len(args) > 0 {
				return r.inner(args, c.DynArgs)
			}
		case "doskey":
			if len(args) > 0 && strings.Contains(strings.Join(args, " "), "=") {
				return r.medium("session.alias", "defines macros for this session")
			}
		}
		return r.readOnly()
	case "path":
		if len(args) == 0 {
			return r.readOnly()
		}
		return r.medium("session.path", "changes PATH for this session")
	case "set":
		if len(args) == 0 || len(args) == 1 && !strings.Contains(args[0], "=") && !strings.HasPrefix(args[0], "/") {
			r.add("credentials.env", Medium, "prints environment variables, which may include secrets")
			return true
		}
		return r.medium("session.var", "sets an environment variable for this session")
	case "del", "erase":
		return winDeleteRule(r, cmdSwitch(args, "s"), cmdSwitch(args, "q", "f"), cmdPositionals(args))
	case "rd", "rmdir":
		return winDeleteRule(r, cmdSwitch(args, "s"), cmdSwitch(args, "q"), cmdPositionals(args))
	case "copy", "move", "ren", "rename", "md", "mkdir", "mklink", "xcopy":
		pos := cmdPositionals(args)
		if len(pos) > 0 && c.Name != "md" && c.Name != "mkdir" && c.Name != "ren" && c.Name != "rename" {
			if cls := classifyWritePath(pos[len(pos)-1], r.a.ctx); cls == pathSystem || cls == pathCriticalFile {
				r.add("modifies.system", High, "writes into a system location")
				return true
			}
		}
		if c.Name == "md" || c.Name == "mkdir" {
			return r.medium("modifies.create", "creates directories")
		}
		return r.medium("modifies.copy", "copies, moves or renames files (may overwrite)")
	case "start":
		inner := args
		for len(inner) > 0 && (strings.HasPrefix(inner[0], "/") || inner[0] == "") {
			if strings.EqualFold(inner[0], "/d") && len(inner) > 1 {
				inner = inner[1:]
			}
			inner = inner[1:]
		}
		r.add("app.start", Medium, "starts a program in a new window")
		if len(inner) > 0 {
			r.inner(inner, nil)
		}
		return true
	case "assoc", "ftype":
		if len(args) > 0 && strings.Contains(strings.Join(args, ""), "=") {
			r.add("system.assoc", High, "changes file type associations")
			return true
		}
		return r.readOnly()
	case "date", "time":
		if cmdSwitch(args, "t") || len(args) == 0 {
			if len(args) == 0 {
				return r.medium("system.time", "prompts to change the system date/time")
			}
			return r.readOnly()
		}
		r.add("system.time", High, "changes the system date or time")
		return true
	case "label":
		r.add("disk.label", High, "changes a volume label")
		return true
	}
	return false
}

func winDeleteRule(r *rc, recursive, quiet bool, targets []string) bool {
	worst, wt := pathOrdinary, ""
	for _, t := range targets {
		if cls := classifyDeletePath(t, r.a.ctx); severity(cls) > severity(worst) {
			worst, wt = cls, t
		}
	}
	switch {
	case worst == pathRoot || worst == pathDevice:
		r.add("delete.root", Critical, "deletes from the root of a drive ("+wt+")")
	case worst == pathHome && (recursive || strings.Contains(wt, "*")):
		r.add("delete.home", Critical, "deletes your user profile ("+wt+")")
	case worst == pathSystem:
		r.add("delete.system", Critical, "deletes Windows system files ("+wt+")")
	case worst == pathDynamic && recursive:
		r.add("delete.dynamic", High, "recursively deletes a path built from a variable ("+wt+")")
	case worst == pathCwdWide && recursive:
		r.add("delete.cwd", High, "recursively deletes everything in the current directory")
	case recursive && quiet:
		r.add("delete.recursive", High, "recursively deletes without confirmation (no Recycle Bin)")
	case recursive:
		r.add("delete.recursive", High, "recursively deletes files (no Recycle Bin)")
	case worst == pathCwdWide:
		r.add("delete.cwd", High, "deletes all files in the current directory")
	default:
		r.add("delete.files", Medium, "deletes files (no Recycle Bin)")
	}
	return true
}

// windowsRules handles native Windows executables (from CMD, PowerShell,
// Git Bash or WSL interop).
func windowsRules(r *rc) bool {
	c, args := r.c, r.c.Args
	lower := strings.ToLower(strings.Join(args, " "))
	switch c.Name {
	case "cmd":
		return cmdExeRule(r)
	case "powershell", "pwsh", "powershell_ise":
		return powershellExeRule(r)
	case "format":
		r.add("disk.format", Critical, "formats a drive, erasing all data on it")
		return true
	case "diskpart", "bootrec", "bootsect", "bcdboot":
		r.add("disk.partition", Critical, "changes disks, partitions or boot records")
		return true
	case "bcdedit":
		if len(args) == 0 || cmdSwitch(args, "enum", "v") {
			return r.readOnly()
		}
		r.add("system.boot", Critical, "changes the Windows boot configuration")
		return true
	case "cipher":
		if cmdSwitch(args, "w") {
			r.add("disk.wipe", High, "wipes free space on a drive")
			return true
		}
		if len(args) == 0 {
			return r.readOnly()
		}
		return r.medium("security.encrypt", "changes file encryption")
	case "vssadmin", "wbadmin":
		if strings.Contains(lower, "delete") || strings.Contains(lower, "resize") {
			r.add("backup.delete", Critical, "deletes shadow copies or backups (prevents recovery)")
			return true
		}
		if strings.HasPrefix(lower, "list") || strings.HasPrefix(lower, "get") {
			return r.readOnly()
		}
		return r.medium("backup.change", "changes backups or shadow copies")
	case "reg":
		s := strings.ToLower(firstPositional(args))
		switch s {
		case "query", "compare":
			return r.readOnly()
		case "export":
			return r.medium("modifies.write", "exports registry keys to a file")
		case "save":
			if strings.Contains(lower, `\sam`) || strings.Contains(lower, `\security`) || strings.Contains(lower, `hklm\system`) {
				r.add("credentials.registry", Critical, "dumps registry hives that contain password hashes")
				return true
			}
			return r.medium("modifies.write", "saves registry keys to a file")
		case "delete", "add", "import", "restore", "load", "unload", "copy":
			if strings.Contains(lower, "hklm") || strings.Contains(lower, "hkey_local_machine") {
				r.add("system.registry", High, "changes machine-wide registry settings")
			} else {
				r.add("system.registry", Medium, "changes registry settings")
			}
			return true
		}
		return false
	case "sc":
		s := strings.ToLower(firstPositional(args))
		if strings.HasPrefix(s, `\\`) && len(positionals(args)) > 1 {
			s = strings.ToLower(positionals(args)[1])
		}
		switch s {
		case "query", "queryex", "qc", "qdescription", "qfailure", "getdisplayname", "getkeyname", "enumdepend", "sdshow", "qtriggerinfo":
			return r.readOnly()
		case "start", "continue":
			return r.medium("system.service", "starts a Windows service")
		}
		r.add("system.service", High, "stops, deletes or reconfigures a Windows service")
		return true
	case "net":
		s := strings.ToLower(firstPositional(args))
		switch {
		case (s == "user" || s == "localgroup" || s == "group" || s == "accounts") && (strings.Contains(lower, "/add") || strings.Contains(lower, "/delete") || strings.Contains(lower, "/active") || len(positionals(args)) >= 3):
			if strings.Contains(lower, "administrators") {
				r.add("system.users.admin", Critical, "changes membership of the Administrators group")
			} else {
				r.add("system.users", High, "changes user accounts or groups")
			}
		case s == "stop" || s == "pause":
			r.add("system.service", High, "stops a Windows service")
		case s == "start" && len(positionals(args)) > 1:
			return r.medium("system.service", "starts a Windows service")
		case s == "share" && (strings.Contains(lower, "/delete") || strings.Contains(lower, "=")):
			r.add("system.share", High, "creates or deletes network shares")
		case s == "use" && len(positionals(args)) > 1:
			return r.medium("network.share", "connects or disconnects network drives")
		default:
			return r.readOnly()
		}
		return true
	case "netsh":
		switch {
		case strings.Contains(lower, "state off") || strings.Contains(lower, "opmode disable"):
			r.add("security.firewall", Critical, "turns off the Windows firewall")
		case strings.Contains(lower, " show") || strings.HasPrefix(lower, "show") || strings.Contains(lower, " dump"):
			return r.readOnly()
		default:
			r.add("network.config", High, "changes network or firewall configuration")
		}
		return true
	case "schtasks":
		if cmdSwitch(args, "query") {
			return r.readOnly()
		}
		r.add("system.tasks", High, "creates, changes or deletes scheduled tasks")
		return true
	case "takeown", "icacls", "cacls", "attrib":
		if c.Name == "icacls" && !(cmdSwitch(args, "grant", "deny", "remove", "reset", "setowner", "setintegritylevel", "restore", "inheritance")) ||
			c.Name == "attrib" && !strings.ContainsAny(lower, "+-") {
			return r.readOnly()
		}
		for _, p := range cmdPositionals(args) {
			if cls := classifyDeletePath(p, r.a.ctx); cls == pathSystem || cls == pathRoot {
				r.add("perm.system", Critical, "changes ownership or permissions of system files")
				return true
			}
		}
		if c.Name == "attrib" {
			return r.medium("perm.attr", "changes file attributes")
		}
		r.add("perm.change", High, "changes file ownership or permissions")
		return true
	case "shutdown":
		if cmdSwitch(args, "a") {
			return r.readOnly()
		}
		r.add("system.power", High, "shuts down, restarts or logs off the computer")
		return true
	case "taskkill", "tskill":
		for _, a := range args {
			if criticalProcess(a) {
				r.add("process.critical", Critical, "kills a critical Windows process (can crash the system)")
				return true
			}
		}
		if cmdSwitch(args, "f") {
			return r.medium("process.kill", "forcibly stops a process (unsaved work is lost)")
		}
		return r.medium("process.kill", "stops a process")
	case "setx":
		if len(args) > 0 && strings.EqualFold(args[0], "path") {
			r.add("system.path", High, "permanently rewrites PATH (setx truncates it to 1024 characters)")
			return true
		}
		if cmdSwitch(args, "m") {
			r.add("system.env", High, "permanently changes a machine-wide environment variable")
			return true
		}
		return r.medium("system.env", "permanently sets a user environment variable")
	case "runas", "sudo":
		r.add("privilege.escalation", High, "runs with administrator privileges")
		if p := cmdPositionals(args); len(p) > 0 {
			r.a.nested(p[len(p)-1], env.FamilyCmd, 0)
		}
		return true
	case "certutil":
		switch {
		case strings.Contains(lower, "urlcache"):
			r.add("network.download", High, "downloads a file using certutil (a common malware technique)")
		case strings.Contains(lower, "-decode") || strings.Contains(lower, "/decode"):
			return r.medium("modifies.decode", "decodes data to a file")
		case strings.Contains(lower, "-hashfile") || strings.Contains(lower, "/hashfile") || strings.Contains(lower, "-dump"):
			return r.readOnly()
		default:
			r.add("security.certs", High, "changes certificate stores")
		}
		return true
	case "forfiles":
		if code, ok := valueAfterFold(args, "/c", "-c"); ok {
			code = strings.ReplaceAll(strings.Trim(code, `"`), "@", "")
			r.a.nested(code, env.FamilyCmd, 0)
			r.ro, r.added = true, true
			return true
		}
		return r.readOnly() // without /c it only lists files
	case "bitsadmin":
		r.add("network.download", High, "downloads or uploads files in the background")
		return true
	case "mshta", "regsvr32", "rundll32", "wscript", "cscript", "installutil", "msbuild", "regasm", "regsvcs":
		if strings.Contains(lower, "http") || strings.Contains(lower, "javascript:") || strings.Contains(lower, "vbscript:") ||
			strings.Contains(lower, "comsvcs") && strings.Contains(lower, "minidump") {
			r.add("remote.exec", Critical, "runs remote or hidden code through a system binary")
			return true
		}
		r.add("code.run", High, "runs code through a system binary")
		return true
	case "wmic":
		switch {
		case strings.Contains(lower, " delete") || strings.Contains(lower, "call terminate") || strings.Contains(lower, "shadowcopy"):
			r.add("system.wmi", High, "deletes or terminates through WMI")
		case strings.Contains(lower, "call create") || strings.Contains(lower, " set "):
			r.add("system.wmi", High, "starts processes or changes settings through WMI")
		default:
			return r.readOnly()
		}
		return true
	case "robocopy":
		if cmdSwitch(args, "mir", "purge") {
			r.add("delete.mirror", High, "mirrors directories, deleting extra files at the destination")
			return true
		}
		if cmdSwitch(args, "move", "mov") {
			return r.medium("modifies.move", "moves files")
		}
		if cmdSwitch(args, "l") {
			return r.readOnly()
		}
		return r.medium("modifies.copy", "copies files")
	case "wsl", "wslconfig":
		switch {
		case strings.Contains(lower, "--unregister") || strings.Contains(lower, "/unregister"):
			r.add("wsl.unregister", Critical, "deletes a WSL distribution and all of its files")
		case strings.Contains(lower, "--shutdown") || strings.Contains(lower, "--terminate"):
			return r.medium("wsl.stop", "stops WSL distributions")
		case strings.Contains(lower, "-l") || strings.Contains(lower, "--list") || strings.Contains(lower, "--status") || strings.Contains(lower, "--version"):
			return r.readOnly()
		case exactArg(args, "-e", "--exec", "--"):
			if i := indexOf(args, "--"); i < len(args)-1 && args[i] == "--" {
				return r.inner(args[i+1:], nil)
			}
			return r.medium("wsl.run", "runs a command inside WSL")
		default:
			return r.medium("wsl.run", "runs commands inside WSL")
		}
		return true
	case "ipconfig":
		if cmdSwitch(args, "release", "renew", "flushdns", "registerdns", "setclassid") {
			return r.medium("network.config", "changes network adapter state")
		}
		return r.readOnly()
	case "cmdkey", "vaultcmd":
		if cmdSwitch(args, "list", "listcreds", "listschema", "list:") {
			r.add("credentials.list", Medium, "lists stored credential entries")
			return true
		}
		r.add("credentials.store", High, "adds or deletes stored Windows credentials")
		return true
	case "ntdsutil", "mimikatz", "procdump", "procdump64", "secretsdump", "pypykatz", "lazagne":
		r.add("credentials.dump", Critical, "dumps credential material from the system")
		return true
	case "sfc", "dism", "chkdsk", "defrag", "cleanmgr", "powercfg", "fsutil", "compact", "manage-bde", "mountvol", "subst", "pnputil", "devcon":
		switch {
		case c.Name == "chkdsk" && !cmdSwitch(args, "f", "r", "x", "b"):
			return r.readOnly()
		case c.Name == "powercfg" && cmdSwitch(args, "l", "list", "q", "query", "a", "availablesleepstates", "getactivescheme", "batteryreport", "energy"):
			return r.readOnly()
		case c.Name == "fsutil" && strings.Contains(lower, "query"):
			return r.readOnly()
		case c.Name == "manage-bde" && cmdSwitch(args, "status"):
			return r.readOnly()
		case c.Name == "pnputil" && cmdSwitch(args, "enum-drivers", "enum-devices", "e"):
			return r.readOnly()
		case c.Name == "mountvol" && (cmdSwitch(args, "d", "p") || strings.Contains(lower, "/d")):
			r.add("disk.mount", High, "removes a volume mount point")
			return true
		case c.Name == "manage-bde" || c.Name == "fsutil" && strings.Contains(lower, "setzerodata"):
			r.add("disk.encrypt", High, "changes BitLocker or low-level filesystem settings")
			return true
		}
		return r.medium("system.maintenance", "changes system or disk settings (usually needs administrator rights)")
	case "tasklist", "systeminfo", "hostname", "whoami", "ping", "tracert", "pathping", "nslookup", "netstat", "arp", "route", "getmac",
		"driverquery", "query", "qwinsta", "quser", "openfiles", "gpresult", "msinfo32", "wevtutil", "winver", "clip", "curl", "tar", "ssh", "explorer", "notepad", "code":
		switch c.Name {
		case "route":
			if s := strings.ToLower(firstPositional(args)); s == "add" || s == "delete" || s == "change" || cmdSwitch(args, "f") {
				r.add("network.config", High, "changes the routing table")
				return true
			}
		case "wevtutil":
			if s := strings.ToLower(firstPositional(args)); s == "cl" || s == "clear-log" || s == "sl" || s == "set-log" || s == "um" {
				r.add("system.logs", High, "clears or changes event logs")
				return true
			}
		case "arp":
			if cmdSwitch(args, "d", "s") || exactArg(args, "-d", "-s") {
				return r.medium("network.config", "changes the ARP cache")
			}
		case "curl":
			return curlRule(r)
		case "tar":
			return posixRules(r)
		case "ssh":
			return posixRules(r)
		case "explorer", "notepad", "code":
			return r.medium("app.open", "opens an application")
		case "query":
			if len(args) > 0 && !strings.EqualFold(args[0], "user") && !strings.EqualFold(args[0], "session") && !strings.EqualFold(args[0], "process") {
				return r.medium("system.query", "runs a system query")
			}
		}
		return r.readOnly()
	}
	return false
}

func valueAfterFold(args []string, flags ...string) (string, bool) {
	for i, a := range args {
		for _, f := range flags {
			if strings.EqualFold(a, f) && i+1 < len(args) {
				return args[i+1], true
			}
		}
	}
	return "", false
}

// cmdExeRule analyses `cmd /c "..."` invocations.
func cmdExeRule(r *rc) bool {
	args := r.c.Args
	for i, a := range args {
		la := strings.ToLower(a)
		if la == "/c" || la == "/k" || la == "/r" {
			code := strings.Join(args[i+1:], " ")
			if strings.TrimSpace(code) == "" {
				break
			}
			r.a.nested(code, env.FamilyCmd, 0)
			r.ro, r.added = true, true
			return true
		}
	}
	if r.stage > 0 {
		r.added = true
		return true
	}
	r.add("shell.interactive", Medium, "starts a new Command Prompt")
	return true
}

// powershellExeRule analyses powershell.exe / pwsh invocations.
func powershellExeRule(r *rc) bool {
	args := r.c.Args
	for i, a := range args {
		la := strings.ToLower(a)
		if !strings.HasPrefix(la, "-") && !strings.HasPrefix(la, "/") {
			continue
		}
		p := strings.TrimLeft(la, "-/")
		switch {
		case p == "encodedcommand" || p == "enc" || p == "e" || p == "ec" || strings.HasPrefix("encodedcommand", p) && len(p) >= 2 && p != "ex" && p != "exe" && p != "execution" && !strings.HasPrefix("executionpolicy", p):
			if i+1 < len(args) {
				if decoded, ok := decodeUTF16Base64(args[i+1]); ok {
					r.add("obfuscated.encoded", High, "runs a base64-encoded PowerShell command (hidden from casual review)")
					r.a.nested(decoded, env.FamilyPowerShell, 0)
					return true
				}
			}
			r.add("obfuscated.encoded", High, "runs an encoded PowerShell command that ezsh cannot read")
			return true
		case p == "command" || p == "c" || strings.HasPrefix("command", p) && len(p) >= 2 && p != "co":
			code := strings.Join(args[i+1:], " ")
			if code == "-" || strings.TrimSpace(code) == "" {
				break
			}
			if strings.HasPrefix(strings.TrimSpace(code), "{") {
				code = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(code), "{"), "}")
			}
			r.a.nested(code, env.FamilyPowerShell, 0)
			r.ro, r.added = true, true
			return true
		case p == "file" || p == "f":
			r.add("script.run", Medium, "runs a PowerShell script file")
			return true
		case p == "executionpolicy" || p == "ep" || p == "exec":
			if i+1 < len(args) && (strings.EqualFold(args[i+1], "bypass") || strings.EqualFold(args[i+1], "unrestricted")) {
				r.add("security.policy", Medium, "bypasses the PowerShell execution policy")
			}
		}
	}
	if r.stage > 0 || r.added {
		r.added = true
		return true
	}
	r.add("shell.interactive", Medium, "starts a new PowerShell session")
	return true
}

func decodeUTF16Base64(s string) (string, bool) {
	b, err := base64.StdEncoding.DecodeString(strings.Trim(s, `"'`))
	if err != nil || len(b)%2 != 0 {
		return "", false
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return string(utf16.Decode(u)), true
}
