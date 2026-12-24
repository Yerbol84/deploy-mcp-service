// Package docker — минимальный клиент Docker Engine API по локальному endpoint
// (unix socket на Linux, named pipe Docker Desktop на Windows).
// Своя реализация вместо SDK: нужен маленький образ и полный контроль над аргументами
// (IQD-ARCH-005: никакой оболочки, только массив аргументов и типизированные поля).
package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// Client — клиент Engine API.
type Client struct {
	http *http.Client
	base string
}

// NewUnix создаёт клиент к /var/run/docker.sock (или иному сокету).
func NewUnix(socket string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	return &Client{http: &http.Client{Transport: tr, Timeout: 0}, base: "http://docker"}
}

// NewEndpoint создаёт клиент к локальному Engine API по платформенному endpoint:
// unix-socket на Linux, named pipe Docker Desktop на Windows (IQD-WIN-003).
func NewEndpoint(endpoint string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return platform.DialEndpoint(ctx, endpoint)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	return &Client{http: &http.Client{Transport: tr, Timeout: 0}, base: "http://docker"}
}

// NewHTTP создаёт клиент к TCP-эндпоинту Engine API (тесты/удалённый docker).
func NewHTTP(base string) *Client {
	return &Client{http: &http.Client{Timeout: 0}, base: strings.TrimRight(base, "/")}
}

// APIError — ошибка Engine API.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("docker: %d %s", e.Status, strings.TrimSpace(e.Body))
}

// IsNotFound — объект отсутствует.
func IsNotFound(err error) bool { return statusIs(err, http.StatusNotFound) }

// IsNotModified — операция не изменила состояние (304: уже остановлен и т.п.).
func IsNotModified(err error) bool { return statusIs(err, http.StatusNotModified) }

func statusIs(err error, code int) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == code
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("docker: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		return &APIError{Status: resp.StatusCode, Body: string(b)}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// Ping проверяет доступность демона.
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/_ping", nil, nil)
}

// Version — версия демона.
func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"Version"`
	}
	err := c.do(ctx, http.MethodGet, "/version", nil, &v)
	return v.Version, err
}

// Image — сведения об образе.
type Image struct {
	ID           string   `json:"Id"`
	RepoDigests  []string `json:"RepoDigests"`
	Size         int64    `json:"Size"`
	Architecture string   `json:"Architecture"`
	Os           string   `json:"Os"`
}

// InspectImage читает образ; ErrNotFound, если его нет.
func (c *Client) InspectImage(ctx context.Context, ref string) (Image, error) {
	var img Image
	err := c.do(ctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil, &img)
	return img, err
}

// Pull тянет образ по ссылке (repo:tag или repo@sha256:…). Прогресс отбрасывается, ошибки — из потока.
func (c *Client) Pull(ctx context.Context, ref string) error {
	q := url.Values{"fromImage": {ref}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("docker: pull %s: %w", ref, err)
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var m struct {
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&m); err == io.EOF {
			break
		} else if err != nil {
			return fmt.Errorf("docker: pull %s: %w", ref, err)
		}
		if m.Error != "" {
			return fmt.Errorf("docker: pull %s: %s", ref, m.Error)
		}
	}
	if resp.StatusCode >= 400 {
		return &APIError{Status: resp.StatusCode, Body: "pull failed"}
	}
	return nil
}

// ContainerSpec — параметры создания контейнера. Никаких privileged/devices/host-сетей (IQD-MAN-006).
type ContainerSpec struct {
	Name  string
	Image string
	Env   []string
	Cmd   []string
	// Entrypoint — переопределяет ENTRYPOINT образа (для миграторов и фиксированных команд).
	Entrypoint []string
	Labels     map[string]string
	Networks   []string
	// Aliases — DNS-алиасы на сетях: network -> [alias] (Docker EndpointsConfig.Aliases).
	Aliases           map[string][]string
	Ports             map[string]string // "8080/tcp" -> "127.0.0.1:18001"
	CPUs              float64
	Memory            int64
	MemoryReservation int64
	PidsLimit         int64
	ReadOnly          bool
	User              string
	StopSignal        string
	StopGrace         int
	WorkingDir        string
	// Binds — тома: "volume-name:/в/контейнере" или "/ход:путь:/в/контейнере" (данные IQD: 0750, владелец uid приложения).
	Binds []string
	// OneShot — разовый контейнер (мигратор, init): без restart-политики.
	OneShot bool
	// HostNetwork — сеть хоста (edge-контейнер cloudflared, доступ к loopback узла).
	HostNetwork bool
	// CapAdd — capabilities, добавляемые после сброса всех (CapDrop=ALL). Нужны только
	// официальным entrypoint'ам (например postgres: chown/setuid при старте).
	CapAdd []string
}

// Container — состояние контейнера.
type Container struct {
	ID    string `json:"Id"`
	Name  string
	State struct {
		Status       string `json:"Status"`
		Running      bool   `json:"Running"`
		ExitCode     int    `json:"ExitCode"`
		StartedAt    string `json:"StartedAt"`
		RestartCount int    `json:"RestartCount"`
		Health       *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// Stats — одноразовый снимок статистики контейнера (для дашборда, ADR-116).
type Stats struct {
	CPUPercent  float64 `json:"cpu_percent"`
	MemoryUsage int64   `json:"memory_bytes"`
	MemoryLimit int64   `json:"memory_limit"`
}

// Stats читает one-shot статистику контейнера (GET /containers/{id}/stats?stream=false).
// Ошибка возвращается вызывающему (в дашборде — «нет данных»), паники нет.
func (c *Client) Stats(ctx context.Context, id string) (Stats, error) {
	var raw struct {
		MemoryStats struct {
			Usage int64 `json:"usage"`
			Limit int64 `json:"limit"`
			Stats struct {
				Cache int64 `json:"cache"`
			} `json:"stats"`
		} `json:"memory_stats"`
		CPUStats struct {
			CPUUsage struct {
				TotalUsage  uint64   `json:"total_usage"`
				PercpuUsage []uint64 `json:"percpu_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
			OnlineCPUs     uint32 `json:"online_cpus"`
		} `json:"cpu_stats"`
		PreCPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
	}
	if err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/stats?stream=false", nil, &raw); err != nil {
		return Stats{}, err
	}
	st := Stats{MemoryUsage: raw.MemoryStats.Usage, MemoryLimit: raw.MemoryStats.Limit}
	// Как `docker stats`: кэш страниц (cache) не считается занятой памятью.
	if raw.MemoryStats.Stats.Cache > 0 && st.MemoryUsage > raw.MemoryStats.Stats.Cache {
		st.MemoryUsage -= raw.MemoryStats.Stats.Cache
	}
	cpuDelta := float64(raw.CPUStats.CPUUsage.TotalUsage) - float64(raw.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(raw.CPUStats.SystemCPUUsage) - float64(raw.PreCPUStats.SystemCPUUsage)
	online := raw.CPUStats.OnlineCPUs
	if online == 0 {
		online = uint32(len(raw.CPUStats.CPUUsage.PercpuUsage))
	}
	if online == 0 {
		online = 1
	}
	if cpuDelta > 0 && sysDelta > 0 {
		st.CPUPercent = (cpuDelta / sysDelta) * float64(online) * 100.0
	}
	return st, nil
}

// Info — сведения о Docker Engine для дашборда (версия и число контейнеров).
type Info struct {
	ServerVersion string `json:"server_version"`
	Containers    int    `json:"containers"`
	Running       int    `json:"containers_running"`
}

// Info читает GET /info (версия Engine, количество контейнеров).
func (c *Client) Info(ctx context.Context) (Info, error) {
	var raw struct {
		ServerVersion     string `json:"ServerVersion"`
		Containers        int    `json:"Containers"`
		ContainersRunning int    `json:"ContainersRunning"`
	}
	if err := c.do(ctx, http.MethodGet, "/info", nil, &raw); err != nil {
		return Info{}, err
	}
	return Info{ServerVersion: raw.ServerVersion, Containers: raw.Containers, Running: raw.ContainersRunning}, nil
}

// CreateContainer создаёт контейнер и возвращает id.
func (c *Client) CreateContainer(ctx context.Context, s ContainerSpec) (string, error) {
	type portBinding struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}
	exposed := map[string]struct{}{}
	bindings := map[string][]portBinding{}
	for cport, host := range s.Ports {
		exposed[cport] = struct{}{}
		hostIP, hostPort, _ := strings.Cut(host, ":")
		bindings[cport] = append(bindings[cport], portBinding{HostIP: hostIP, HostPort: hostPort})
	}
	hc := map[string]any{
		"PortBindings":      bindings,
		"ReadonlyRootfs":    s.ReadOnly,
		"SecurityOpt":       []string{"no-new-privileges:true"},
		"CapDrop":           []string{"ALL"},
		"PidsLimit":         s.PidsLimit,
		"Memory":            s.Memory,
		"MemoryReservation": s.MemoryReservation,
		"NanoCpus":          int64(s.CPUs * 1e9),
		"RestartPolicy":     restartPolicy(s.OneShot),
		"StopSignal":        s.StopSignal,
		"StopTimeout":       s.StopGrace,
		"Binds":             s.Binds,
	}
	if len(s.CapAdd) > 0 {
		hc["CapAdd"] = s.CapAdd
	}
	body := map[string]any{
		"Image":      s.Image,
		"Env":        s.Env,
		"Labels":     s.Labels,
		"HostConfig": hc,
	}
	if len(s.Cmd) > 0 {
		body["Cmd"] = s.Cmd
	}
	if len(s.Entrypoint) > 0 {
		body["Entrypoint"] = s.Entrypoint
	}
	if len(exposed) > 0 {
		body["ExposedPorts"] = exposed
	}
	if s.User != "" {
		body["User"] = s.User
	}
	if s.WorkingDir != "" {
		body["WorkingDir"] = s.WorkingDir
	}
	if s.HostNetwork {
		body["HostConfig"].(map[string]any)["NetworkMode"] = "host"
	} else if len(s.Networks) > 0 {
		ep := map[string]any{}
		if al := s.Aliases[s.Networks[0]]; len(al) > 0 {
			ep["Aliases"] = al
		}
		body["NetworkingConfig"] = map[string]any{
			"EndpointsConfig": map[string]any{s.Networks[0]: ep},
		}
	}
	var res struct {
		ID string `json:"Id"`
	}
	q := url.Values{"name": {s.Name}}
	if err := c.do(ctx, http.MethodPost, "/containers/create?"+q.Encode(), body, &res); err != nil {
		return "", err
	}
	// Остальные сети подключаются после создания.
	if s.HostNetwork {
		return res.ID, nil
	}
	for _, n := range s.Networks[min(1, len(s.Networks)):] {
		if err := c.ConnectNetwork(ctx, n, res.ID); err != nil {
			return res.ID, err
		}
	}
	return res.ID, nil
}

func restartPolicy(oneShot bool) map[string]any {
	if oneShot {
		return map[string]any{"Name": "no"}
	}
	return map[string]any{"Name": "unless-stopped"}
}

// Start запускает контейнер.
func (c *Client) Start(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/containers/"+id+"/start", nil, nil)
}

// Stop останавливает контейнер с таймаутом.
func (c *Client) Stop(ctx context.Context, id string, timeout int) error {
	path := fmt.Sprintf("/containers/%s/stop?t=%d", id, timeout)
	err := c.do(ctx, http.MethodPost, path, nil, nil)
	if IsNotModified(err) {
		return nil // уже остановлен
	}
	return err
}

// ForceRemove удаляет контейнер принудительно (остановит, если запущен).
func (c *Client) ForceRemove(ctx context.Context, nameOrID string) error {
	err := c.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(nameOrID)+"?force=1&v=0", nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// Remove удаляет контейнер (с томами только при явном флаге).
func (c *Client) Remove(ctx context.Context, id string, volumes bool) error {
	path := fmt.Sprintf("/containers/%s?force=0&v=%t", id, volumes)
	err := c.do(ctx, http.MethodDelete, path, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// Inspect читает контейнер по имени или id.
func (c *Client) Inspect(ctx context.Context, ref string) (Container, error) {
	var ct Container
	err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(ref)+"/json", nil, &ct)
	return ct, err
}

// List фильтрует контейнеры по меткам.
func (c *Client) List(ctx context.Context, labels map[string]string) ([]Container, error) {
	filters := map[string]map[string]bool{"label": {}}
	for k, v := range labels {
		filters["label"][k+"="+v] = true
	}
	b, _ := json.Marshal(filters)
	q := url.Values{"filters": {string(b)}, "all": {"1"}}
	var out []struct {
		ID     string            `json:"Id"`
		Names  []string          `json:"Names"`
		Image  string            `json:"Image"`
		State  string            `json:"State"`
		Status string            `json:"Status"`
		Labels map[string]string `json:"Labels"`
	}
	if err := c.do(ctx, http.MethodGet, "/containers/json?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	// Список возвращает сокращённую форму: State — строка, Health — префикс в Status.
	res := make([]Container, 0, len(out))
	for _, o := range out {
		c := Container{ID: o.ID, Name: o.ID[:min(12, len(o.ID))]}
		if len(o.Names) > 0 {
			c.Name = o.Names[0]
		}
		c.State.Status = o.State
		c.State.Running = o.State == "running"
		c.Config.Image = o.Image
		c.Config.Labels = o.Labels
		res = append(res, c)
	}
	return res, nil
}

// Logs возвращает stdout+stderr контейнера, до tail строк и не более maxBytes (IQD-SEC-012).
func (c *Client) Logs(ctx context.Context, ref string, tail int, maxBytes int64) ([]byte, error) {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {fmt.Sprint(tail)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/containers/"+url.PathEscape(ref)+"/logs?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &APIError{Status: resp.StatusCode, Body: string(b)}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, err
	}
	return Demux(raw), nil
}

// Demux снимает 8-байтовые заголовки мультиплексирования Docker.
func Demux(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for len(b) >= 8 {
		size := int(b[4])<<24 | int(b[5])<<16 | int(b[6])<<8 | int(b[7])
		if size < 0 || 8+size > len(b) {
			break
		}
		out = append(out, b[8:8+size]...)
		b = b[8+size:]
	}
	if len(out) == 0 {
		return b
	}
	return out
}

// Exec запускает команду в контейнере (Docker exec) и возвращает stdout/stderr и код выхода.
// Секреты передаются через env, не через argv (IQD-SEC-009).
func (c *Client) Exec(ctx context.Context, container string, cmd, env []string) (string, int, error) {
	body := map[string]any{"AttachStdout": true, "AttachStderr": true, "Cmd": cmd}
	if len(env) > 0 {
		body["Env"] = env
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := c.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(container)+"/exec", body, &created); err != nil {
		return "", -1, err
	}
	startBody := map[string]any{"Detach": false, "Tty": false}
	raw, _ := json.Marshal(startBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/exec/"+url.PathEscape(created.ID)+"/start", bytes.NewReader(raw))
	if err != nil {
		return "", -1, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", -1, fmt.Errorf("docker: exec start: %w", err)
	}
	out, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", -1, &APIError{Status: resp.StatusCode, Body: string(out)}
	}
	if readErr != nil {
		return "", -1, readErr
	}
	var info struct {
		ExitCode int  `json:"ExitCode"`
		Running  bool `json:"Running"`
	}
	if err := c.do(ctx, http.MethodGet, "/exec/"+url.PathEscape(created.ID)+"/json", nil, &info); err != nil {
		return string(Demux(out)), -1, err
	}
	return string(Demux(out)), info.ExitCode, nil
}

// CopyToContainer копирует файлы в контейнер через Engine API (PUT /containers/{id}/archive).
// Ключи files — пути относительно destDir; путь с завершающим "/" создаёт каталог.
// Не зависит от путей хоста: работает и когда executor сам запущен в контейнере.
func (c *Client) CopyToContainer(ctx context.Context, container, destDir string, files map[string][]byte) error {
	if len(files) == 0 {
		return nil
	}
	dirs := map[string]bool{}
	entries := map[string][]byte{}
	for name, data := range files {
		clean := strings.TrimPrefix(path.Clean("/"+name), "/")
		if clean == "" || clean == "." {
			return fmt.Errorf("docker: некорректный путь в архиве %q", name)
		}
		if strings.HasSuffix(name, "/") {
			dirs[clean] = true
			continue
		}
		entries[clean] = data
		// Родительские каталоги добавляем явно, чтобы распаковка не зависела от прав.
		for dir := path.Dir(clean); dir != "." && dir != "/"; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	names := make([]string, 0, len(dirs)+len(entries))
	for d := range dirs {
		names = append(names, d+"/")
	}
	for f := range entries {
		names = append(names, f)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, n := range names {
		if strings.HasSuffix(n, "/") {
			hdr := &tar.Header{Name: n, Mode: 0o755, Typeflag: tar.TypeDir, ModTime: time.Unix(0, 0)}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			continue
		}
		data := entries[n]
		hdr := &tar.Header{Name: n, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := tw.Write(data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	q := url.Values{"path": {destDir}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut,
		c.base+"/containers/"+url.PathEscape(container)+"/archive?"+q.Encode(), bytes.NewReader(buf.Bytes()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("docker: copy to %s: %w", container, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		return &APIError{Status: resp.StatusCode, Body: string(b)}
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// NetworkSpec — сеть продукта.
type NetworkSpec struct {
	Name     string
	Internal bool
	Labels   map[string]string
}

// NetworkGateway — gateway сети (первый IPAM-подсети), используется как адрес хоста
// из контейнеров (host-gateway). Work 013: host-network продукты слушают 0.0.0.0
// на хосте, Caddy и healthcheck IQD достигают их через этот IP.
func (c *Client) NetworkGateway(ctx context.Context, name string) (string, error) {
	var raw struct {
		IPAM struct {
			Config []struct {
				Gateway string `json:"Gateway"`
			} `json:"Config"`
		} `json:"IPAM"`
	}
	if err := c.do(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil, &raw); err != nil {
		return "", err
	}
	for _, cfg := range raw.IPAM.Config {
		if cfg.Gateway != "" {
			return cfg.Gateway, nil
		}
	}
	return "", fmt.Errorf("network %s: gateway не найден", name)
}

// EnsureNetwork создаёт сеть, если её нет.
func (c *Client) EnsureNetwork(ctx context.Context, s NetworkSpec) error {
	var n struct {
		ID string `json:"Id"`
	}
	err := c.do(ctx, http.MethodGet, "/networks/"+url.PathEscape(s.Name), nil, &n)
	if err == nil {
		return nil
	}
	if !IsNotFound(err) {
		return err
	}
	body := map[string]any{
		"Name":           s.Name,
		"Driver":         "bridge",
		"Internal":       s.Internal,
		"Labels":         s.Labels,
		"CheckDuplicate": true,
	}
	return c.do(ctx, http.MethodPost, "/networks/create", body, nil)
}

// ConnectNetwork подключает контейнер к сети (идемпотентно).
func (c *Client) ConnectNetwork(ctx context.Context, network, containerID string) error {
	body := map[string]any{"Container": containerID}
	err := c.do(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/connect", body, nil)
	if err != nil && strings.Contains(err.Error(), "already exists") {
		return nil
	}
	return err
}

// RemoveNetwork удаляет сеть, если она пуста.
func (c *Client) RemoveNetwork(ctx context.Context, name string) error {
	err := c.do(ctx, http.MethodDelete, "/networks/"+url.PathEscape(name), nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}
