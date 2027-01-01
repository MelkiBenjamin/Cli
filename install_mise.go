package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"net"
	"time"
	"encoding/hex"
	crand "crypto/rand"
)

const latestURL = "https://github.com/jdx/mise/releases/download/v2026.4.24/mise-v2026.4.24-linux-x64-musl.tar.gz"

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func localBin() string {
	home, err := os.UserHomeDir()
	must(err)
	dir := filepath.Join(home, ".local", "bin")
	must(os.MkdirAll(dir, 0o755))
	return dir
}

func extractMiseFromURL(url, dir string) string {
	resp, err := http.Get(url)
	must(err)
	defer resp.Body.Close()

	buffered := bufio.NewReaderSize(resp.Body, 128*1024)
	gz, err := gzip.NewReader(buffered)
	must(err)
	defer gz.Close()

	misePath := filepath.Join(dir, "mise")
	tr := tar.NewReader(gz)

	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		must(err)

		if h.Typeflag != tar.TypeReg || !strings.HasSuffix(h.Name, "/mise") {
			continue
		}

		bin, err := os.OpenFile(misePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		must(err)

		_, err = io.Copy(bin, tr)
		must(err)
		must(bin.Close())

		return misePath
	}
	panic("binaire mise introuvable")
}

func installMise() string {
    dir := localBin()
	misePath := extractMiseFromURL(latestURL, dir)
	fmt.Println("mise installé dans", misePath)

	home, err := os.UserHomeDir()
	must(err)
	miseShims := filepath.Join(home, ".local", "share", "mise", "shims")

	// Injection des shims et de ~/.local/bin dans le PATH de Go
	newPath := fmt.Sprintf("%s:%s:%s", miseShims, dir, os.Getenv("PATH"))
	must(os.Setenv("PATH", newPath))

	return misePath
}

func readTools(jsonFile string) []string {
	file, err := os.Open(jsonFile)
	must(err)
	defer file.Close()

	var tools []string
	must(json.NewDecoder(file).Decode(&tools))

	return tools
}

type Tool struct {
	Name    string
	Version string
	URL     string
}

var bundles = map[string][]Tool{
	"forgejo": {
		{Name: "forgejo-runner", Version: "12.13", URL: "https://code.forgejo.org/forgejo/runner/releases/download/v12.13.0/forgejo-runner-12.13.0-linux-amd64"},
	    {Name: "forgejo", Version: "15.0.3", URL: "https://codeberg.org/forgejo/forgejo/releases/download/v15.0.3/forgejo-15.0.3-linux-amd64"},
	},
	"helm": {
		{Name: "helm", Version: "3.14.0"},
		{Name: "aqua:arttor/helmify", Version: "0.4.19"},
	},
	"kubectl": {
		{Name: "kubectl", Version: "1.37.2"},
		{Name: "kompose", Version: "1.38.0"},
	},
	"terraform": {
		{Name: "terraform", Version: "1.17.1"},
	},
	"k3s": {
		{Name: "k3s", Version: "1.37.2+k3s1"},
	},
	"docker": {
		{
			Name:    "docker",
			Version: "29.9.3",
			URL:     "https://download.docker.com/linux/static/stable/x86_64/docker-29.9.3.tgz",
		},
		{
			Name:    "dockerizer",
			Version: "1.0.0",
			URL:     "https://github.com/MelkiBenjamin/Cli/raw/refs/heads/main/my-artifact.zip",
		},
	},
}

func expand(tools []string) []Tool {
	var result []Tool

	for _, t := range tools {
		if bundle, ok := bundles[t]; ok {
			result = append(result, bundle...)
		}
	}
	return result
}

func prepaMise(tools []Tool) []string { // prépare la commande mise
	var args []string
	args = append(args, "use")
	for _, t := range tools {
		if t.URL == "" {
			args = append(args, t.Name+"@"+t.Version)
		} else {
			args = append(args,
				fmt.Sprintf("http:%s[url=%s]@%s", t.Name, t.URL, t.Version),
			)
		}
	}
	fmt.Println("Running:", args)
	return args
}

func hasTool(tools []Tool, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func runShell(command string, args ...string) { // Pour lancer des commandes shell
    fullCommand := command
	if len(args) > 0 {
        fullCommand += " " + strings.Join(args, " ")
    }
	cmd := exec.Command("sh", "-lc", fullCommand)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	must(cmd.Run())
}

func startDaemon(logPath string, command string, args ...string) error {
	cmd := exec.Command(command, args...)
	logFile, err := os.Create(logPath)
	must(err)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	return cmd.Start()
}

func runMise(misePath string, tools []Tool) { // pour installer les outils
	args := prepaMise(tools)
	runShell(misePath, args...)
}

func ConfigForgejo() (string) {
	fmt.Println("\n[*] --- Démarrage de Forgejo ---")
	home, _ := os.UserHomeDir()
	forgejoDir := filepath.Join(home, "forgejo")

	// Création explicite du dossier custom/conf et du fichier app.ini AVANT le démarrage
	confDir := filepath.Join(forgejoDir, "custom", "conf")
	must(os.MkdirAll(confDir, 0o755))
	appIniPath := filepath.Join(confDir, "app.ini")

	if _, err := os.Stat(appIniPath); os.IsNotExist(err) {
		initialConfig := fmt.Sprintf(`
[security]
INSTALL_LOCK = true

[database]
DB_TYPE = sqlite3
PATH    = %s

[repository]
ENABLE_PUSH_CREATE_USER = true
`, filepath.Join(forgejoDir, "data", "forgejo.db"))

		must(os.WriteFile(appIniPath, []byte(initialConfig), 0o644))
		fmt.Println("[+] Fichier app.ini initialisé.")
	}

	// Démarrage du démon Forgejo
	fmt.Println("[*] Démarrage du démon Forgejo...")
	must(startDaemon("forgejo.log", "forgejo", "web", "--work-path", forgejoDir))

	for i := 0; i < 10; i++ {
	if conn, err := net.DialTimeout("tcp", "127.0.0.1:3000", 500*time.Millisecond); err == nil {
		conn.Close()
		break
	}
	time.Sleep(500 * time.Millisecond)
    }

	fmt.Println("[+] Forgejo est prêt sur http://localhost:3000.")
	return forgejoDir
}

func ConfigRunner(forgejoDir string) string {
	fmt.Println("\n[*] --- Configuration Déclarative du Runner CI/CD ---")

	// 1. Génération d'un secret hexadécimal de 40 caractères
	secretBytes := make([]byte, 20)
	_, err := crand.Read(secretBytes)
	must(err)
	sharedSecret := hex.EncodeToString(secretBytes)

	// 2. Enregistrement côté Forgejo (serveur CLI) et récupération de l'UUID
	cmd := exec.Command("forgejo", "forgejo-cli", "actions", "register",
		"--name", "runner-zero-touch",
		"--secret", sharedSecret,
		"--work-path", forgejoDir)

    out, err := cmd.CombinedOutput()
	if err != nil {
		fmt.Printf("Erreur lors de l'enregistrement: %s\n", string(out))
		must(err)
	}
	runnerUUID := strings.TrimSpace(string(out))

	fmt.Printf("[+] Runner enregistré. UUID : %s\n", runnerUUID)

	configPath := filepath.Join(forgejoDir, "runner-config.yaml")

	// 3. Écriture du fichier de configuration automatique .forgejo-runner
	runnerConfig := fmt.Sprintf(`
log: 
  level: debug
runner:
  capacity: 2
  labels:
    - "self-hosted:host"
server:
  connections:
    local-forgejo:
      url: "http://localhost:3000"
      uuid: "%s"
      token: "%s"
`, runnerUUID, sharedSecret)

	must(os.WriteFile(configPath, []byte(runnerConfig), 0o600))
	fmt.Printf("[+] Configuration .forgejo-runner générée : %s\n", configPath)

	fmt.Println("\n[*] Démarrage du runner Forgejo (logs redirigés dans runner.log)...")
	must(startDaemon("runner.log", "forgejo-runner", "daemon", "-c", configPath))

	return configPath
}

func createAdmin(forgejoDir string) (string, string) {
	fmt.Println("\n[*] --- Création de user administrateur")

	userBytes := make([]byte, 8)
    passBytes := make([]byte, 16)
    _, _ = crand.Read(userBytes)
    _, _ = crand.Read(passBytes)

    adminUser := "admin_" + hex.EncodeToString(userBytes)
    adminPass := hex.EncodeToString(passBytes)
	adminEmail := adminUser + "@localhost"
	
	runShell("forgejo", "admin", "user", "create",
		"--username", adminUser,
		"--password", adminPass,
		"--email", adminEmail,
		"--admin",
		"--work-path", forgejoDir)

	return adminUser, adminPass
}

func configGit(user, password string) {
	_ = os.RemoveAll(".git")
	fmt.Println("Initialisation et configuration déclarative de Git...")
	
	// 1. Bootstrap structurel obligatoire
	runShell("git init -b main")

	// 2. Déclaration de l'état désiré dans .git/config
	gitConfigContent := fmt.Sprintf(`[core]
	repositoryformatversion = 0
	filemode = true
	bare = false
	logallrefupdates = true
[init]
	defaultBranch = main
[user]
	name = %s
	email = %s@localhost
[transfer]
	credentialsInUrl = allow
[remote "origin"]
	url = http://%s:%s@localhost:3000/%s/app-repo.git
	fetch = +refs/heads/*:refs/remotes/origin/*
`, user, user, user, password, user)

	configPath := filepath.Join(".git", "config")
	must(os.WriteFile(configPath, []byte(gitConfigContent), 0o644))
	fmt.Println("[+] Fichier .git/config généré avec succès de manière déclarative.")
}

func configK3sRootless1() error {
	homeDir, err := os.UserHomeDir()
	must(err)

	fmt.Println("[*] Configuration d'AppArmor pour K3s Rootless...")
    miseK3sBin := filepath.Join(homeDir, ".local", "share", "mise", "installs", "k3s", "1.37.2+k3s1", "k3s")

	// Création et application du profil AppArmor officiel
	appArmorConfig := fmt.Sprintf(`abi <abi/4.0>,
include <tunables/global>

%s flags=(unconfined) {
  userns,
}`, miseK3sBin)
		
    profileFileName := strings.ReplaceAll(strings.TrimPrefix(miseK3sBin, "/"), "/", ".")
	cmdEcho := fmt.Sprintf("echo '%s' | sudo tee /etc/apparmor.d/%s > /dev/null", appArmorConfig, profileFileName)
	
	runShell(cmdEcho)
	runShell("sudo systemctl restart apparmor.service")

	// 2. CONFIGURATION DES CGROUPS v2 (Délégation systemd pour le cpuset)
	runShell("sudo mkdir -p /etc/systemd/system/user@.service.d")
	delegateConfig := `[Service]
Delegate=cpu memory io cpuset pids`
	
	cmdDelegate := fmt.Sprintf("echo '%s' | sudo tee /etc/systemd/system/user@.service.d/delegate.conf > /dev/null", delegateConfig)
	runShell(cmdDelegate)
	runShell("sudo systemctl daemon-reload")
	runShell(fmt.Sprintf("sudo systemctl restart user@%d.service", os.Getuid()))

	logPath := filepath.Join(homeDir, "k3s.log")
	
	systemdUserDir := filepath.Join(homeDir, ".config", "systemd", "user")
	servicePath := filepath.Join(systemdUserDir, "k3s-rootless.service")

	must(os.MkdirAll(systemdUserDir, 0755))

	k3sCmd := fmt.Sprintf("/bin/sh -c '%s server --rootless --snapshotter=fuse-overlayfs >> %s 2>&1'", miseK3sBin, logPath)

	serviceContent := fmt.Sprintf(`[Unit]
Description=K3s Rootless
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart=%s
Delegate=yes
KillMode=mixed
LimitNOFILE=infinity
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
StartLimitBurst=3
StartLimitInterval=60s
TimeoutStartSec=0
Restart=always
RestartSec=2
TimeoutSec=0

[Install]
WantedBy=default.target
`, k3sCmd)

	must(os.WriteFile(servicePath, []byte(serviceContent), 0644))

	// Forcer l'export de XDG_RUNTIME_DIR au cas où pour systemctl
	os.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", os.Getuid()))

	runShell("systemctl", "--user", "daemon-reload")
	runShell("systemctl", "--user", "enable", "--now", "k3s-rootless")

    //time.Sleep(20 * time.Second)
    os.Setenv("KUBECONFIG", filepath.Join(homeDir, ".kube", "k3s.yaml"))
    // Pause pour laisser K3s s'initialiser ou crasher
    //runShell("export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/k3s.yaml}"")
    kubeconfig := filepath.Join(homeDir, ".kube", "k3s.yaml")
    cmd := fmt.Sprintf(
	"deadline=$(( $(date +%%s) + 180 )); until [ -s %q ] && %q kubectl --kubeconfig=%q wait --for=condition=Ready nodes --all --timeout=10s >/dev/null 2>&1; do [ \"$(date +%%s)\" -ge \"$deadline\" ] && exit 1; sleep 2; done",
	kubeconfig,
	miseK3sBin,
	kubeconfig,
    )
    runShell(cmd)

	return nil
}

func CreateArgoCDAppRaw(filename, user, password string) error {
	// Construction dynamique de l'URL du dépôt avec les identifiants
	repoURL := fmt.Sprintf("http://%s:%s@localhost:3000/%s/app-repo.git", user, password, user)

	yamlContent := fmt.Sprintf(`apiVersion: argoproj.io/v1alpha1
kind: AppProject
metadata:
  name: default
  namespace: argocd
spec:
  sourceRepos:
    - '*'
  destinations:
    - namespace: '*'
      server: '*'
  clusterResourceWhitelist:
    - group: '*'
      kind: '*'
---
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
    name: appli 
    namespace: argocd
spec:
    project: default
    source:
        repoURL: '%s'
        targetRevision: HEAD
        path: docker-compose
    destination:
        server: 'https://kubernetes.default.svc'
        namespace: appli
    syncPolicy:
        automated:
            prune: true
            selfHeal: true
        syncOptions:
        - CreateNamespace=true
`, repoURL)

	os.WriteFile(filename, []byte(yamlContent), 0644)
	
	fmt.Printf("Fichier '%s' créé avec succès avec l'URL : %s\n", filename, repoURL)
    runShell(`echo modif-fichier && VM_IP=$(hostname -I | cut -d' ' -f1) && sed -i "s|localhost:3000|${VM_IP}:3000|g" application.yaml`)
	return nil
}

func WorflowsGit(tools []Tool) {
	fmt.Println("\n[*] --- Génération worflows Git ---")
	must(os.MkdirAll(".github/workflows", 0o755))
	isMicro := false
	if _, err := os.Stat("Install.json"); err == nil {
		// Mode Expert : on regarde les outils déclarés
		isMicro = hasTool(tools, "kubectl") || hasTool(tools, "k3s") || hasTool(tools, "helm")
	} else {
		// Mode Automatique : on se base sur la structure du compose généré
		isMicro = AutoIsMicroservice()
	}

	workflowContent := `name: CI/CD Pipeline
on: [push]
jobs:
  build:
    runs-on: self-hosted
    steps:
      - run: ls -alh
      - uses: actions/checkout@v7.0.1
        with:
          ref: main
          sparse-checkout: |
            go.mod
            main.go
      - name: Build Docker Image
        run: docker build --network=host --progress=plain -t app-prod:v1 .
`
	if isMicro {
        workflowContent += `
  argoCD:
    runs-on: self-hosted
    steps:
      - name: install argocd
        run: |
          kubectl create namespace argocd
          kubectl apply -n argocd --server-side --force-conflicts -f https://raw.githubusercontent.com/argoproj/argo-cd/v3.5.6/manifests/core-install.yaml
          kubectl rollout status deployment -n argocd
  registry:
    runs-on: self-hosted
    needs: [build]
    steps:
      - run: |
          SOCK_PATH="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/k3s/containerd/containerd.sock"
          docker save app-prod:v1 -o /tmp/app-prod-v1.tar
          k3s ctr --address "$SOCK_PATH" --namespace k8s.io images import /tmp/app-prod-v1.tar
          rm -f /tmp/app-prod-v1.tar
  deploy:
    runs-on: self-hosted
    needs: [argoCD, registry]
    steps:
      - uses: actions/checkout@v7.0.1
        with:
          ref: main
          sparse-checkout: |
            application.yaml
      - name: Deploy Kubernetes
        run: kubectl apply -f application.yaml
`
	} else {
		workflowContent += `
      - name: Deploy Docker Compose
        run: docker compose --progress=plain up -d 
`
	}
	must(os.WriteFile(".github/workflows/main.yaml", []byte(workflowContent), 0o644))
}

var cmdDockerizer = `
    dockerizer . && \
    sed -i '1,5d' Dockerfile && \
    sed -i '1,3d' docker-compose.yml && \
	sed -i "s|alpine:latest|scratch|" Dockerfile && \
    sed -i '/^[[:space:]]*RUN apk --no-cache add ca-certificates[[:space:]]*$/d' Dockerfile && \
	sed -i -E 's/^[[:space:]]*USER[[:space:]]+appuser([[:space:]]|$)/USER nobody:nobody\1/' Dockerfile && \
	sed -i -E 's|^[[:space:]]*RUN addgroup -S appgroup && adduser -S appuser -G appgroup[[:space:]]*$|COPY --from=builder /etc/passwd /etc/passwd|' Dockerfile && \
	sed -i -E 's|^[[:space:]]*RUN chown -R appuser:appgroup /app[[:space:]]*$|COPY --from=builder /etc/group /etc/group|' Dockerfile && \
	cp .env.example .env && \
    sed -i "s|.*build:.*|    image: app-prod:v1|" docker-compose.yml && \
    sed -i '/context:/d; /dockerfile:/d' docker-compose.yml && \
	sed -i '/^    image:/a \    labels:\n      kompose.service.type: LoadBalancer' docker-compose.yml && \
	{ find . -name "*.go" -exec grep -qE "http\.ListenAndServe|http\.Serve|Listen\(" {} + || \
    sed -i -e "/EXPOSE/d" -e "/HEALTHCHECK/,+1d" Dockerfile; }
`

func startGenerate(tools []Tool) {
	if hasTool(tools, "docker") {
		runShell(cmdDockerizer)	// lance dockerizer.dev et corrige dockerfile 	
	}

	if hasTool(tools, "kompose") {
		runShell("cp .env.example .env")
		runShell("kompose convert") // lance kompose pour manifest k8s
	}

	if hasTool(tools, "helm") {
		runShell("kompose convert -c") // lance kompose pour helm chart
	}
}

func installAutoDocker(misePath string) []Tool {
    fmt.Println("🤖 Aucun Install.json. Lancement du mode automatique...")	// On récupère le bundle docker
	tools := append(bundles["forgejo"], bundles["docker"]...)

	runMise(misePath, tools)
	
	return tools
}

func AutoIsMicroservice() bool { // Regle pour vérifier si apli microservices 
	data, err := os.ReadFile("docker-compose.yml")
	return err == nil && strings.Count(string(data), "image:") > 1
}

func installAndGenerateK8s(misePath string) {
    fmt.Println("🏢 Architecture multiple détectée -> Passage à K8s")
    
    k8sTools := append(bundles["kubectl"], bundles["helm"]...)
    
    runMise(misePath, k8sTools)
    startGenerate(k8sTools)
}

func microservicesk8s(misePath string) bool {
    if AutoIsMicroservice() {
            installAndGenerateK8s(misePath)
		    return true
    } else {
            fmt.Println("📦 Monolithe détecté -> On reste sur Docker Compose.")
		    return false
    }
}

func gitAddCommitPush() {
	runShell("git add Dockerfile docker-compose.yml .env *.go go.mod *.yaml .github/")
	runShell("echo verif")
	runShell("[ -d docker-compose ] && git add docker-compose/ || true")
	runShell("git commit -m 'Zero-Touch: Auto-generated pipeline'")
	runShell("git push -u origin main --force")
	fmt.Println("[+] Pipeline GitOps déployé !")
}

func stepInstallAndConfig(misePath string) ([]Tool, string, string) {
	fmt.Println("\n=== ÉTAPE 1 : INSTALLATION ET CONFIGURATION ===")
	var tools []Tool
	if _, err := os.Stat("Install.json"); err == nil {
		// Mode Expert
		tools = append(bundles["forgejo"], expand(readTools("Install.json"))...)
		runMise(misePath, tools)
		if hasTool(tools, "k3s") {
			fmt.Println("[*] Mode Expert : Démarrage de k3s server...")
			configK3sRootless1()
		}
	} else {
		// Mode Automatique
		tools = installAutoDocker(misePath)
	}
	forgejoDir := ConfigForgejo()
	adminUser, adminPass := createAdmin(forgejoDir)
	ConfigRunner(forgejoDir)
	configGit(adminUser, adminPass)

	return tools, adminUser, adminPass
}

func stepGenerate(misePath string, tools []Tool, adminUser, adminPass string) {
	fmt.Println("\n=== ÉTAPE 2 : GÉNÉRATION DES ARTÉFACTS ===")
	startGenerate(tools)
	isMicro := hasTool(tools, "kubectl") || hasTool(tools, "k3s") || hasTool(tools, "helm")
	if _, err := os.Stat("Install.json"); err != nil {
		isMicro = microservicesk8s(misePath)
	}
	if isMicro {
		CreateArgoCDAppRaw("application.yaml", adminUser, adminPass)
	}
	WorflowsGit(tools)
}

func main() { 
	// Headless IDP : prepare, genere et publie un projet deployable.
	// Étape 1 : Prerequis, install et config outils selon 2 modes : "expert" (outils dans json+forgejo) ou "automatique" (outils Docker, Forgejo et selon regle k8s ou non)
    misePath := installMise()
    tools, adminUser, adminPass := stepInstallAndConfig(misePath)
	// Étape 2 : Principale, metier DevOps avec Generation des yaml et fichier DevOps (Dockerfile, Docker Compose, Manifest K8s, Helm, workflows actions)
    stepGenerate(misePath, tools, adminUser, adminPass)
	// Étape 3 : Deploiement Push
	gitAddCommitPush()

	fmt.Println("\n[🎉] Toute les etapes sont complète et exécutée avec succès !")
}
