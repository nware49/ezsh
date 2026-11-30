package env

import (
	"sort"
	"strings"
)

// KnownUtilities is the curated list of tools whose presence is reported to
// the model. Discovery only lists directories; nothing is executed.
var KnownUtilities = []string{
	// version control & forges
	"git", "gh", "glab", "svn", "hg",
	// containers & cloud
	"docker", "podman", "kubectl", "helm", "terraform", "aws", "az", "gcloud",
	// languages & package managers
	"python", "python3", "py", "pip", "pip3", "uv", "pipx", "conda", "poetry",
	"node", "npm", "npx", "pnpm", "yarn", "bun", "deno",
	"go", "cargo", "rustc", "java", "mvn", "gradle", "dotnet", "ruby", "gem", "php", "composer",
	"make", "cmake", "gcc", "clang",
	// search & text
	"rg", "fd", "fdfind", "fzf", "jq", "yq", "bat", "eza", "tree", "ag", "ack",
	"gsed", "gfind", "gdate", "gstat", "gawk", "gxargs",
	// network
	"curl", "wget", "ssh", "scp", "rsync", "nc", "dig", "nslookup",
	// archives
	"tar", "zip", "unzip", "7z", "gzip", "xz", "zstd",
	// processes & system
	"lsof", "ss", "netstat", "fuser", "pgrep", "pkill", "htop", "btop",
	"systemctl", "journalctl", "service", "launchctl", "sudo", "doas", "gsudo",
	// OS package managers
	"brew", "port", "apt", "apt-get", "dnf", "yum", "pacman", "zypper", "apk", "snap", "flatpak", "nix",
	"winget", "choco", "scoop",
	// editors, multiplexers, clipboard
	"code", "vim", "nvim", "nano", "tmux", "xclip", "xsel", "wl-copy", "pbcopy", "clip",
	// misc
	"ollama", "codex", "sqlite3", "psql", "mysql", "redis-cli", "ffmpeg", "openssl",
}

// windowsExecExts are the executable extensions considered on Windows.
var windowsExecExts = []string{".exe", ".cmd", ".bat", ".com", ".ps1"}

// DetectUtilities returns the KnownUtilities present on PATH. In WSL, the
// Windows directories mounted under /mnt are skipped: they are slow to list
// over the 9P bridge and their tools need an explicit .exe suffix anyway.
func DetectUtilities(p Probe, inWSL bool) []string {
	want := map[string]bool{}
	for _, u := range KnownUtilities {
		want[u] = true
	}
	windows := p.GOOS() == "windows"
	found := map[string]bool{}
	seenDir := map[string]bool{}
	for _, dir := range p.PathDirs() {
		if dir == "" || seenDir[dir] {
			continue
		}
		seenDir[dir] = true
		if inWSL && strings.HasPrefix(dir, "/mnt/") {
			continue
		}
		names, err := p.ReadDirNames(dir)
		if err != nil {
			continue
		}
		for _, n := range names {
			name := n
			if windows {
				lower := strings.ToLower(n)
				matched := false
				for _, ext := range windowsExecExts {
					if strings.HasSuffix(lower, ext) {
						name = strings.TrimSuffix(lower, ext)
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			if want[name] {
				found[name] = true
			}
		}
	}
	out := make([]string, 0, len(found))
	for n := range found {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
