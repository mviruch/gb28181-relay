// relay_cli：调用 gb28181-relay 设备/平台管理 HTTP 接口（无鉴权）的命令行工具。
//
//	GET    /api/devices              POST /api/devices              DELETE /api/devices/{deviceId}
//	GET    /api/platforms            POST /api/platforms            DELETE /api/platforms/{id}
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

const defaultURL = "http://127.0.0.1:18080"

var validCameras = []string{"camera_front", "camera_left", "camera_right", "camera_rear"}

// ---------- 与 relay 接口对应的 JSON 结构 ----------

type channel struct {
	ChannelID string `json:"channelId"`
	Name      string `json:"name,omitempty"`
	Camera    string `json:"camera"`
}

// deviceBody 是 POST /api/devices 的请求体（DeviceConfig JSON）。
type deviceBody struct {
	DeviceID string    `json:"deviceId"`
	Platform string    `json:"platform"`
	Vid      int       `json:"vid"`
	Name     string    `json:"name,omitempty"`
	Username string    `json:"username,omitempty"`
	Password string    `json:"password,omitempty"`
	Channels []channel `json:"channels"`
}

// device 是设备列表/添加返回的 DTO（不含密码）。
type device struct {
	DeviceID      string    `json:"deviceId"`
	Platform      string    `json:"platform"`
	Vid           int       `json:"vid"`
	Name          string    `json:"name,omitempty"`
	Username      string    `json:"username,omitempty"`
	Channels      []channel `json:"channels"`
	RegOK         bool      `json:"regOK"`
	Registering   bool      `json:"registering"`
	VehicleOnline bool      `json:"vehicleOnline"`
}

// platformBody 是 POST /api/platforms 的请求体。数字用指针，未指定的字段不发送，由 relay 填默认值。
type platformBody struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	Port      *int   `json:"port,omitempty"`
	ServerID  string `json:"serverId"`
	Domain    string `json:"domain,omitempty"`
	Transport string `json:"transport,omitempty"`
	Expires   *int   `json:"expires,omitempty"`
	Keepalive *int   `json:"keepalive,omitempty"`
	Password  string `json:"password,omitempty"`
}

// platform 是平台 DTO（不含密码）。
type platform struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	ServerID  string `json:"serverId"`
	Domain    string `json:"domain"`
	Transport string `json:"transport"`
	Expires   int    `json:"expires"`
	Keepalive int    `json:"keepalive"`
}

// ---------- 命令与 flag ----------

var (
	baseURL string

	// device
	devDeviceID string
	devPlatform string
	devVid      int
	devName     string
	devUsername string
	devPassword string
	devChannels []string
	devFile     string

	// platform
	platID        string
	platHost      string
	platPort      int
	platServerID  string
	platDomain    string
	platTransport string
	platExpires   int
	platKeepalive int
	platPassword  string
	platFile      string
)

var rootCmd = &cobra.Command{
	Use:           "relay_cli",
	Short:         "gb28181-relay 设备/平台 HTTP 接口命令行工具",
	SilenceUsage:  true,
	SilenceErrors: true,
}

var deviceCmd = &cobra.Command{
	Use:   "device",
	Short: "设备：list / add / delete",
}

var platformCmd = &cobra.Command{
	Use:   "platform",
	Short: "平台：list / add / delete",
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func init() {
	rootCmd.PersistentFlags().StringVar(&baseURL, "url", defaultURL, "relay HTTP 接口地址")

	for _, c := range []*cobra.Command{deviceAddCmd, deviceDeleteCmd} {
		c.Flags().StringVar(&devDeviceID, "device-id", "", "设备编号 deviceId")
	}
	deviceAddCmd.Flags().StringVar(&devPlatform, "platform", "", "平台 id，对应 platforms[].id")
	deviceAddCmd.Flags().IntVar(&devVid, "vid", 0, "车辆编号 vid，必须 > 0")
	deviceAddCmd.Flags().StringVar(&devName, "name", "", "设备显示名，空则用 deviceId")
	deviceAddCmd.Flags().StringVar(&devUsername, "username", "", "digest 用户名，空则用 deviceId")
	deviceAddCmd.Flags().StringVar(&devPassword, "password", "", "设备密码，覆盖平台密码")
	deviceAddCmd.Flags().StringArrayVar(&devChannels, "channel", nil, "通道 channelId,camera[,name]，可重复；camera: "+strings.Join(validCameras, "|"))
	deviceAddCmd.Flags().StringVar(&devFile, "file", "", "直接把该 JSON 文件作为请求体，不能和字段 flag 同时使用")

	for _, c := range []*cobra.Command{platformAddCmd, platformDeleteCmd} {
		c.Flags().StringVar(&platID, "id", "", "平台 id")
	}
	platformAddCmd.Flags().StringVar(&platHost, "host", "", "上级平台 SIP host")
	platformAddCmd.Flags().IntVar(&platPort, "port", 0, "上级平台 SIP 端口，默认 5060")
	platformAddCmd.Flags().StringVar(&platServerID, "server-id", "", "上级平台 serverId")
	platformAddCmd.Flags().StringVar(&platDomain, "domain", "", "域，默认 serverId 前 10 位")
	platformAddCmd.Flags().StringVar(&platTransport, "transport", "", "udp | tcp，默认 udp")
	platformAddCmd.Flags().IntVar(&platExpires, "expires", 0, "REGISTER 过期秒数，默认 3600")
	platformAddCmd.Flags().IntVar(&platKeepalive, "keepalive", 0, "心跳间隔秒数，默认 60")
	platformAddCmd.Flags().StringVar(&platPassword, "password", "", "平台共享 digest 密码")
	platformAddCmd.Flags().StringVar(&platFile, "file", "", "直接把该 JSON 文件作为请求体，不能和字段 flag 同时使用")

	deviceCmd.AddCommand(deviceListCmd, deviceAddCmd, deviceDeleteCmd)
	platformCmd.AddCommand(platformListCmd, platformAddCmd, platformDeleteCmd)
	rootCmd.AddCommand(deviceCmd, platformCmd)
}

// ---------- device ----------

var deviceListCmd = &cobra.Command{
	Use:   "list",
	Short: "列出设备",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var out struct {
			Devices []device `json:"devices"`
		}
		if err := doJSON(cmd, http.MethodGet, "/api/devices", nil, &out); err != nil {
			return err
		}
		printDevices(cmd.OutOrStdout(), out.Devices)
		return nil
	},
}

var deviceAddCmd = &cobra.Command{
	Use:   "add",
	Short: "添加设备（字段 flag，或 --file JSON）",
	Args:  cobra.NoArgs,
	Example: `  relay_cli device add --device-id 34020000001320000001 --platform p1 --vid 10001 --name relay-cam-1 \
      --channel 34020000001320000001,camera_front,ch1-flv --channel 34020000001320000002,camera_rear,ch2-flv
  relay_cli device add --file device.json`,
	RunE: func(cmd *cobra.Command, args []string) error {
		body, err := deviceAddBody(cmd)
		if err != nil {
			return err
		}
		var d device
		if err := doJSON(cmd, http.MethodPost, "/api/devices", body, &d); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "added deviceId=%s\n", d.DeviceID)
		printDevices(cmd.OutOrStdout(), []device{d})
		return nil
	},
}

var deviceDeleteCmd = &cobra.Command{
	Use:   "delete [deviceId]",
	Short: "按 deviceId 删除设备",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := resolveID(cmd, args, "device-id")
		if err != nil {
			return err
		}
		var out struct {
			Deleted string `json:"deleted"`
		}
		if err := doJSON(cmd, http.MethodDelete, "/api/devices/"+url.PathEscape(id), nil, &out); err != nil {
			return err
		}
		if out.Deleted == "" {
			out.Deleted = id
		}
		fmt.Fprintf(cmd.OutOrStdout(), "deleted deviceId=%s\n", out.Deleted)
		return nil
	},
}

var deviceAddFieldFlags = []string{"device-id", "platform", "vid", "name", "username", "password", "channel"}

func deviceAddBody(cmd *cobra.Command) ([]byte, error) {
	f := cmd.Flags()
	if f.Changed("file") {
		for _, name := range deviceAddFieldFlags {
			if f.Changed(name) {
				return nil, fmt.Errorf("--file 不能和 --%s 同时使用", name)
			}
		}
		return readJSONFile(devFile)
	}
	if devDeviceID == "" {
		return nil, errors.New("缺少 --device-id")
	}
	if devPlatform == "" {
		return nil, errors.New("缺少 --platform")
	}
	if devVid <= 0 {
		return nil, fmt.Errorf("--vid 必须 > 0，收到 %d", devVid)
	}
	if len(devChannels) == 0 {
		return nil, errors.New("缺少 --channel，至少一个，格式 channelId,camera[,name]")
	}
	chs := make([]channel, 0, len(devChannels))
	for _, s := range devChannels {
		ch, err := parseChannel(s)
		if err != nil {
			return nil, err
		}
		chs = append(chs, ch)
	}
	return json.Marshal(deviceBody{
		DeviceID: devDeviceID,
		Platform: devPlatform,
		Vid:      devVid,
		Name:     devName,
		Username: devUsername,
		Password: devPassword,
		Channels: chs,
	})
}

// parseChannel 解析 channelId,camera[,name]。
func parseChannel(s string) (channel, error) {
	parts := strings.SplitN(s, ",", 3)
	if len(parts) < 2 {
		return channel{}, fmt.Errorf("--channel 格式应为 channelId,camera[,name]，收到 %q", s)
	}
	ch := channel{ChannelID: strings.TrimSpace(parts[0]), Camera: strings.TrimSpace(parts[1])}
	if len(parts) == 3 {
		ch.Name = strings.TrimSpace(parts[2])
	}
	if ch.ChannelID == "" {
		return channel{}, fmt.Errorf("--channel 缺少 channelId：%q", s)
	}
	ok := false
	for _, c := range validCameras {
		if ch.Camera == c {
			ok = true
		}
	}
	if !ok {
		return channel{}, fmt.Errorf("--channel camera 只能是 %s，收到 %q", strings.Join(validCameras, "|"), ch.Camera)
	}
	return ch, nil
}

// ---------- platform ----------

var platformListCmd = &cobra.Command{
	Use:   "list",
	Short: "列出平台",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var out struct {
			Platforms []platform `json:"platforms"`
		}
		if err := doJSON(cmd, http.MethodGet, "/api/platforms", nil, &out); err != nil {
			return err
		}
		printPlatforms(cmd.OutOrStdout(), out.Platforms)
		return nil
	},
}

var platformAddCmd = &cobra.Command{
	Use:   "add",
	Short: "添加平台（字段 flag，或 --file JSON）",
	Args:  cobra.NoArgs,
	Example: `  relay_cli platform add --id p1 --host 192.168.1.10 --port 5060 --server-id 34020000002000000001 \
      --domain 3402000000 --transport udp --password 12345678
  relay_cli platform add --file platform.json`,
	RunE: func(cmd *cobra.Command, args []string) error {
		body, err := platformAddBody(cmd)
		if err != nil {
			return err
		}
		var p platform
		if err := doJSON(cmd, http.MethodPost, "/api/platforms", body, &p); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "added id=%s\n", p.ID)
		printPlatforms(cmd.OutOrStdout(), []platform{p})
		return nil
	},
}

var platformDeleteCmd = &cobra.Command{
	Use:   "delete [id]",
	Short: "按 id 删除平台；仍有设备引用时 relay 返回 409",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := resolveID(cmd, args, "id")
		if err != nil {
			return err
		}
		var out struct {
			Deleted string `json:"deleted"`
		}
		if err := doJSON(cmd, http.MethodDelete, "/api/platforms/"+url.PathEscape(id), nil, &out); err != nil {
			return err
		}
		if out.Deleted == "" {
			out.Deleted = id
		}
		fmt.Fprintf(cmd.OutOrStdout(), "deleted id=%s\n", out.Deleted)
		return nil
	},
}

var platformAddFieldFlags = []string{"id", "host", "port", "server-id", "domain", "transport", "expires", "keepalive", "password"}

func platformAddBody(cmd *cobra.Command) ([]byte, error) {
	f := cmd.Flags()
	if f.Changed("file") {
		for _, name := range platformAddFieldFlags {
			if f.Changed(name) {
				return nil, fmt.Errorf("--file 不能和 --%s 同时使用", name)
			}
		}
		return readJSONFile(platFile)
	}
	if platID == "" {
		return nil, errors.New("缺少 --id")
	}
	if platHost == "" {
		return nil, errors.New("缺少 --host")
	}
	if platServerID == "" {
		return nil, errors.New("缺少 --server-id")
	}
	if t := strings.ToLower(platTransport); t != "" && t != "udp" && t != "tcp" {
		return nil, fmt.Errorf("--transport 只能是 udp|tcp，收到 %q", platTransport)
	}
	b := platformBody{
		ID: platID, Host: platHost, ServerID: platServerID, Domain: platDomain,
		Transport: platTransport, Password: platPassword,
	}
	if f.Changed("port") {
		b.Port = &platPort
	}
	if f.Changed("expires") {
		b.Expires = &platExpires
	}
	if f.Changed("keepalive") {
		b.Keepalive = &platKeepalive
	}
	return json.Marshal(b)
}

// ---------- 公共 ----------

// resolveID 取位置参数或 --flag 指定的 id。
func resolveID(cmd *cobra.Command, args []string, flagName string) (string, error) {
	flagVal, _ := cmd.Flags().GetString(flagName)
	flagSet := cmd.Flags().Changed(flagName)
	switch {
	case len(args) == 1 && flagSet:
		if args[0] != flagVal {
			return "", fmt.Errorf("位置参数 %q 和 --%s %q 不一致，只给一个", args[0], flagName, flagVal)
		}
		return args[0], nil
	case len(args) == 1:
		if args[0] == "" {
			return "", errors.New("id 为空")
		}
		return args[0], nil
	case flagSet:
		if flagVal == "" {
			return "", fmt.Errorf("--%s 为空", flagName)
		}
		return flagVal, nil
	}
	return "", fmt.Errorf("缺少 id：给位置参数或 --%s", flagName)
}

func readJSONFile(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("--file 为空")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("%s 不是合法 JSON", path)
	}
	return raw, nil
}

var httpClient = &http.Client{Timeout: 15 * time.Second}

// doJSON 发请求；非 2xx 时把响应里的 {"error":...} 作为 error 返回。out 为 nil 时不解析响应。
func doJSON(cmd *cobra.Command, method, path string, body []byte, out any) error {
	u := strings.TrimRight(baseURL, "/") + path
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(cmd.Context(), method, u, rdr)
	if err != nil {
		return fmt.Errorf("构造请求失败 %s %s: %w", method, u, err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("连接 relay 失败 %s %s: %w", method, u, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("读取响应失败 %s %s: %w", method, u, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s %s 返回 %s: %s", method, path, resp.Status, errorMessage(data))
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("解析响应失败 %s %s: %w", method, path, err)
		}
	}
	return nil
}

func errorMessage(data []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &e) == nil && e.Error != "" {
		return e.Error
	}
	s := strings.TrimSpace(string(data))
	if s == "" {
		return "(空响应)"
	}
	if len(s) > 500 {
		s = s[:500] + "..."
	}
	return s
}

func printDevices(w io.Writer, rows []device) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "deviceId\tplatform\tvid\tname\tusername\tregOK\tregistering\tvehicleOnline\tchannels")
	for _, d := range rows {
		chs := make([]string, 0, len(d.Channels))
		for _, c := range d.Channels {
			chs = append(chs, c.ChannelID+":"+c.Camera)
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%t\t%t\t%t\t%s\n",
			d.DeviceID, d.Platform, d.Vid, d.Name, d.Username,
			d.RegOK, d.Registering, d.VehicleOnline, strings.Join(chs, ","))
	}
	_ = tw.Flush()
	if len(rows) == 0 {
		fmt.Fprintln(w, "(empty)")
	}
}

func printPlatforms(w io.Writer, rows []platform) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "id\thost\tport\tserverId\tdomain\ttransport\texpires\tkeepalive")
	for _, p := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%d\t%d\n",
			p.ID, p.Host, p.Port, p.ServerID, p.Domain, p.Transport, p.Expires, p.Keepalive)
	}
	_ = tw.Flush()
	if len(rows) == 0 {
		fmt.Fprintln(w, "(empty)")
	}
}
