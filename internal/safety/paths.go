package safety

import (
	"path"
	"regexp"
	"strings"
)

type pathClass int

const (
	pathOrdinary     pathClass = iota
	pathCwdWide                // ".", "*", "./*", ".." — everything in the current directory
	pathHome                   // the home directory itself
	pathSystem                 // system directories / configuration
	pathRoot                   // the filesystem or drive root
	pathDevice                 // block devices, physical drives, memory
	pathCriticalFile           // /etc/passwd, /etc/shadow, /etc/sudoers, boot files
	pathSecurity               // ~/.ssh/authorized_keys and similar
	pathShellStartup           // ~/.bashrc, $PROFILE ...
	pathDynamic                // contains a variable we cannot resolve
)

var posixSystemTop = map[string]bool{
	"bin": true, "boot": true, "dev": true, "etc": true, "lib": true, "lib32": true, "lib64": true, "libx32": true,
	"opt": true, "proc": true, "root": true, "sbin": true, "srv": true, "sys": true, "usr": true, "var": true,
	"home": true, "users": true, "system": true, "library": true, "applications": true, "private": true,
	"mnt": true, "media": true, "snap": true, "nix": true, "run": true, "efi": true, "cores": true, "volumes": true,
}

var posixSystemPrefixes = []string{"/etc/", "/boot/", "/usr/", "/bin/", "/sbin/", "/lib/", "/lib64/", "/lib32/", "/sys/", "/proc/",
	"/var/lib/", "/var/spool/", "/system/", "/library/", "/private/etc/", "/opt/homebrew/", "/efi/"}

var blockDeviceRe = regexp.MustCompile(`^/dev/(sd[a-z]|hd[a-z]|vd[a-z]|xvd[a-z]|nvme\d|mmcblk\d|disk\d|rdisk\d|md\d|dm-\d|mapper/|loop\d|mem$|kmem$|port$|sr\d)`)

var winDriveRootRe = regexp.MustCompile(`^(?:[a-z]:)?\\?(?:\*|\*\.\*|\.)?$`)
var wslDriveRe = regexp.MustCompile(`^/mnt/[a-z](/(\*|\.)?)?$`)

// classifyDeletePath classifies a target of a delete/chmod/chown operation.
func classifyDeletePath(raw string, ctx Context) pathClass {
	p := strings.Trim(strings.TrimSpace(raw), `"'`)
	if p == "" {
		return pathOrdinary
	}
	if isWindowsish(p, ctx) {
		return classifyWindowsPath(p, ctx)
	}
	return classifyPOSIXPath(p, ctx)
}

func isWindowsish(p string, ctx Context) bool {
	if ctx.OS == "windows" && !strings.HasPrefix(p, "/") {
		return true
	}
	lp := strings.ToLower(p)
	return len(p) >= 2 && p[1] == ':' || strings.Contains(p, `\`) || strings.HasPrefix(lp, "$env:") || strings.HasPrefix(p, "%")
}

func classifyPOSIXPath(p string, ctx Context) pathClass {
	lp := strings.ToLower(p)
	switch lp {
	case "/", "/*", "/.", "/.*", "//", "/..":
		return pathRoot
	case "~", "~/", "~/*", "~/.", "$home", "${home}", "$home/", "${home}/", "$home/*", "${home}/*", "~/.*":
		return pathHome
	case ".", "./", "*", "./*", "..", "../", ".*", "../*":
		if ctx.Cwd != "" && (ctx.Cwd == "/" || samePath(ctx.Cwd, ctx.Home)) {
			if ctx.Cwd == "/" {
				return pathRoot
			}
			return pathHome
		}
		return pathCwdWide
	}
	if blockDeviceRe.MatchString(lp) {
		return pathDevice
	}
	if wslDriveRe.MatchString(lp) {
		return pathRoot // a whole Windows drive mounted in WSL
	}
	if ctx.Home != "" && !strings.Contains(ctx.Home, `\`) {
		h := strings.TrimRight(ctx.Home, "/")
		if p == h || p == h+"/" || p == h+"/*" {
			return pathHome
		}
	}
	if strings.HasPrefix(lp, "/mnt/") && len(lp) > 6 {
		rest := lp[7:]
		if rest == "/windows" || strings.HasPrefix(rest, "/windows/") || rest == "/users" || rest == "/program files" {
			return pathSystem
		}
	}
	clean := path.Clean(p)
	if strings.HasPrefix(clean, "/") {
		parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
		top := strings.ToLower(parts[0])
		if len(parts) == 1 && posixSystemTop[top] {
			return pathSystem
		}
		if len(parts) == 2 && (parts[1] == "*" || parts[1] == ".*") && posixSystemTop[top] {
			return pathSystem
		}
		if top == "home" || top == "users" {
			if len(parts) == 2 || len(parts) == 3 && parts[2] == "*" {
				return pathHome // someone's home directory
			}
		}
		for _, pre := range posixSystemPrefixes {
			if strings.HasPrefix(strings.ToLower(clean)+"/", pre) {
				return pathSystem
			}
		}
	}
	if strings.Contains(p, "$") || strings.Contains(p, "`") {
		return pathDynamic
	}
	return pathOrdinary
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.TrimRight(a, `/\`) == strings.TrimRight(b, `/\`)
}

var winSystemPrefixes = []string{
	`c:\windows`, `%windir%`, `%systemroot%`, `$env:windir`, `$env:systemroot`, `c:\program files`, `c:\program files (x86)`,
	`$env:programfiles`, `${env:programfiles}`, `%programfiles%`, `%programfiles(x86)%`, `c:\programdata`, `$env:programdata`,
	`%programdata%`, `c:\boot`, `c:\recovery`, `c:\system volume information`, `$env:systemdrive\windows`,
}

func classifyWindowsPath(p string, ctx Context) pathClass {
	lp := strings.ToLower(strings.ReplaceAll(p, "/", `\`))
	lp = strings.TrimSuffix(lp, `\`)
	if strings.HasPrefix(lp, `\\.\`) || strings.HasPrefix(lp, `\\?\physicaldrive`) {
		return pathDevice
	}
	switch lp {
	case "", `\*`, `\`, "$env:systemdrive", `$env:systemdrive\`, `$env:systemdrive\*`, "%systemdrive%", `%systemdrive%\*`:
		return pathRoot
	case "~", `~\*`, "$home", `$home\*`, "$env:userprofile", `$env:userprofile\*`, "%userprofile%", `%userprofile%\*`,
		"${env:userprofile}", "$env:homepath", "%homepath%":
		return pathHome
	case ".", "*", `.\*`, "*.*", `.\*.*`, "..", `..\*`:
		if ctx.Cwd != "" && samePath(strings.ToLower(ctx.Cwd), strings.ToLower(ctx.Home)) {
			return pathHome
		}
		if ctx.Cwd != "" && winDriveRootRe.MatchString(strings.ToLower(strings.TrimSuffix(ctx.Cwd, `\`))) {
			return pathRoot
		}
		return pathCwdWide
	}
	if winDriveRootRe.MatchString(lp) && len(lp) >= 2 && lp[1] == ':' {
		return pathRoot
	}
	if ctx.Home != "" && samePath(lp, strings.ToLower(ctx.Home)) || lp == `c:\users` {
		if lp == `c:\users` {
			return pathSystem
		}
		return pathHome
	}
	if regexp.MustCompile(`^[a-z]:\\users\\[^\\]+(\\\*)?$`).MatchString(lp) {
		return pathHome
	}
	for _, pre := range winSystemPrefixes {
		if lp == pre || strings.HasPrefix(lp, pre+`\`) || strings.HasPrefix(lp, pre) && pre[len(pre)-1] == '%' {
			return pathSystem
		}
	}
	if strings.HasPrefix(lp, "hklm:") || strings.HasPrefix(lp, `hkey_local_machine`) || strings.HasPrefix(lp, `hklm\`) {
		return pathSystem
	}
	if strings.Contains(lp, "$") || strings.Contains(lp, "%") {
		return pathDynamic
	}
	return pathOrdinary
}

var criticalFiles = []string{"/etc/passwd", "/etc/shadow", "/etc/gshadow", "/etc/group", "/etc/sudoers", "/etc/fstab",
	"/etc/hosts", "/proc/sysrq-trigger", "/boot/", `c:\windows\system32\drivers\etc\hosts`, "/etc/pam.d/"}

var shellStartupFiles = []string{".bashrc", ".bash_profile", ".profile", ".zshrc", ".zprofile", ".zshenv", ".zlogin",
	"config.fish", "microsoft.powershell_profile.ps1", "profile.ps1", ".inputrc", ".bash_login", "$profile"}

// classifyWritePath classifies a write/redirect target.
func classifyWritePath(raw string, ctx Context) pathClass {
	p := strings.Trim(strings.TrimSpace(raw), `"'`)
	lp := strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	if blockDeviceRe.MatchString(lp) || strings.HasPrefix(strings.ToLower(p), `\\.\`) {
		return pathDevice
	}
	for _, f := range criticalFiles {
		lf := strings.ReplaceAll(f, `\`, "/")
		if lp == lf || strings.HasSuffix(lf, "/") && strings.HasPrefix(lp, lf) {
			return pathCriticalFile
		}
	}
	if strings.Contains(lp, ".ssh/authorized_keys") || strings.Contains(lp, "/etc/ssh/") || strings.Contains(lp, "/etc/sudoers.d/") {
		return pathSecurity
	}
	base := lp
	if i := strings.LastIndex(lp, "/"); i >= 0 {
		base = lp[i+1:]
	}
	for _, f := range shellStartupFiles {
		if base == f {
			return pathShellStartup
		}
	}
	switch classifyDeletePath(p, ctx) {
	case pathSystem, pathRoot:
		return pathSystem
	}
	return pathOrdinary
}

// --- credentials ---------------------------------------------------------------

var credentialSubstrings = []string{
	".ssh/id_", "/id_rsa", "/id_ed25519", "/id_ecdsa", "/id_dsa", ".aws/credentials", ".aws/config", ".azure/",
	"gcloud/credentials", "application_default_credentials.json", ".netrc", "_netrc", ".pgpass", ".git-credentials",
	".docker/config.json", ".kube/config", ".codex/auth.json", "gh/hosts.yml", ".npmrc", ".pypirc", "/etc/shadow",
	"/etc/gshadow", "/etc/sudoers", ".gnupg/", ".vault-token", "login data", "logins.json", "key4.db",
	".password-store", "microsoft/credentials", "microsoft/protect", "/config/sam", "/config/security", "ntds.dit",
	"keychain", ".config/gcloud", ".terraform.d/credentials", ".cargo/credentials", ".gem/credentials",
}

var credentialBaseNames = map[string]bool{
	"id_rsa": true, "id_ed25519": true, "id_ecdsa": true, "id_dsa": true, "credentials": true, "credentials.json": true,
	".env": true, "secrets.json": true, "secrets.yaml": true, "secrets.yml": true, ".htpasswd": true, "shadow": true,
	"auth.json": true, "token.json": true, ".git-credentials": true, ".netrc": true, ".pgpass": true,
}

var credentialSuffixes = []string{".pem", ".key", ".p12", ".pfx", ".kdbx", ".keystore", ".jks", ".ppk", ".asc"}

// isCredentialPath reports whether an argument names a secret file.
func isCredentialPath(arg string) bool {
	a := strings.Trim(arg, `"'`)
	// curl -d @file, -F name=@file, --data-binary @file
	if i := strings.Index(a, "@"); i >= 0 && (i == 0 || a[i-1] == '=') {
		a = a[i+1:]
	}
	if a == "" || strings.HasPrefix(a, "-") && !strings.Contains(a, "=") {
		return false
	}
	if i := strings.Index(a, "="); i > 0 && strings.HasPrefix(a, "-") {
		a = a[i+1:]
	}
	la := strings.ToLower(strings.ReplaceAll(a, `\`, "/"))
	for _, s := range credentialSubstrings {
		if strings.Contains(la, s) {
			return true
		}
	}
	base := la
	if i := strings.LastIndex(la, "/"); i >= 0 {
		base = la[i+1:]
	}
	if credentialBaseNames[base] || strings.HasPrefix(base, ".env.") && base != ".env.example" && base != ".env.sample" && base != ".env.template" {
		return true
	}
	for _, suf := range credentialSuffixes {
		if strings.HasSuffix(base, suf) && !strings.HasSuffix(base, ".pub"+suf) {
			return true
		}
	}
	return false
}

func looksLikeHistoryFile(arg string) bool {
	la := strings.ToLower(arg)
	return strings.HasSuffix(la, ".bash_history") || strings.HasSuffix(la, ".zsh_history") ||
		strings.HasSuffix(la, "fish_history") || strings.Contains(la, "consolehost_history.txt") ||
		strings.Contains(la, "historysavepath")
}

var secretVarRe = regexp.MustCompile(`(?i)(\$\{?|\$env:|%)[a-z0-9_]*(secret|token|password|passwd|api_?key|private_?key|credential|auth)[a-z0-9_]*`)

func refsSecretVariable(arg string) bool { return secretVarRe.MatchString(arg) }

// metadataOnly commands look at file names or attributes, not contents.
var metadataOnly = map[string]bool{
	"ls": true, "dir": true, "stat": true, "test": true, "[": true, "[[": true, "find": true, "fd": true, "tree": true,
	"chmod": true, "chown": true, "get-childitem": true, "get-item": true, "test-path": true, "get-acl": true,
	"icacls": true, "attrib": true, "touch": true, "mkdir": true, "file": true, "du": true, "wc": false, "rm": true,
	"remove-item": true, "del": true, "erase": true, "where": true, "which": true, "set-acl": true, "ssh-keygen": true,
	"ssh-add": true, "ssh": true, "git": true, "echo": true, "write-output": true, "write-host": true,
	"resolve-path": true, "split-path": true, "join-path": true, "realpath": true, "basename": true, "dirname": true,
	"readlink": true, "ln": true, "mv": true, "move-item": true, "rename-item": true, "code": true, "vim": true,
	"nvim": true, "nano": true, "notepad": true, "explorer": true, "open": true, "xdg-open": true, "lsattr": true, "getfacl": true,
}

// printsValues are commands that print their arguments.
var printsValues = map[string]bool{
	"echo": true, "printf": true, "print": true, "write-output": true, "write-host": true, "write": true, "say": true,
}
