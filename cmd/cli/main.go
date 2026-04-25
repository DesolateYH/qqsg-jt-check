package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

var serverURL string

func init() {
	serverURL = os.Getenv("QQSG_SERVER_URL")
	if serverURL == "" {
		serverURL = "http://localhost:9090"
	}
	serverURL = strings.TrimRight(serverURL, "/")
}

// apiResponse mirrors model.APIResponse
type apiResponse struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

type personSummary struct {
	Name            string `json:"name"`
	CurrentBatch    string `json:"current_batch"`
	PreviousBatch   string `json:"previous_batch"`
	NoChange        bool   `json:"no_change"`
	UnchangedStreak int    `json:"unchanged_streak"`
	LastUpdated     string `json:"last_updated"`
	BatchTotal      int    `json:"batch_total"`
}

type personBatch struct {
	ID         string `json:"id"`
	OCRText    string `json:"ocr_text"`
	Count      int    `json:"count"`
	Screenshot string `json:"screenshot_path"`
	UpdatedAt  string `json:"updated_at"`
	CreatedAt  string `json:"created_at"`
}

type peopleData struct {
	Total int             `json:"total"`
	Items []personSummary `json:"items"`
}

type personDetailData struct {
	Summary personSummary `json:"summary"`
	Batches []personBatch `json:"batches"`
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	switch cmd {
	case "list":
		doList()
	case "search":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "错误: search 命令需要搜索关键词")
			fmt.Fprintln(os.Stderr, "用法: qqsg-cli search <名称>")
			os.Exit(1)
		}
		doSearch(strings.Join(os.Args[2:], " "))
	case "detail":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "错误: detail 命令需要角色名称")
			fmt.Fprintln(os.Stderr, "用法: qqsg-cli detail <名称>")
			os.Exit(1)
		}
		doDetail(strings.Join(os.Args[2:], " "))
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "错误: 未知命令 \"%s\"\n\n", cmd)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("QQ三国军团福利 CLI 工具")
	fmt.Println()
	fmt.Println("用法:")
	fmt.Println("  qqsg-cli list              列出所有角色福利")
	fmt.Println("  qqsg-cli search <名称>     搜索角色")
	fmt.Println("  qqsg-cli detail <名称>     查看角色详情及批次历史")
	fmt.Println("  qqsg-cli help              显示帮助信息")
	fmt.Println()
	fmt.Println("环境变量:")
	fmt.Println("  QQSG_SERVER_URL    服务器地址 (默认: http://localhost:9090)")
}

func doList() {
	data, err := apiGet("/api/people?sort_by=last_updated&order=desc")
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %s\n", err)
		os.Exit(1)
	}

	var pd peopleData
	if err := json.Unmarshal(data, &pd); err != nil {
		fmt.Fprintf(os.Stderr, "错误: 解析响应失败: %s\n", err)
		os.Exit(1)
	}

	fmt.Printf("QQ三国军团福利 - 角色列表 (共 %d 名)\n\n", pd.Total)

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "名称\t当前福利\t上次福利\t连续不变\t最后更新")
	fmt.Fprintln(w, "────\t────────\t────────\t────────\t────────")

	for _, p := range pd.Items {
		prev := p.PreviousBatch
		if prev == "" {
			prev = "-"
		}
		streak := fmt.Sprintf("%d次", p.UnchangedStreak)
		updated := formatTime(p.LastUpdated)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", p.Name, p.CurrentBatch, prev, streak, updated)
	}
	w.Flush()
}

func doSearch(query string) {
	u := fmt.Sprintf("/api/search?q=%s", url.QueryEscape(query))
	data, err := apiGet(u)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %s\n", err)
		os.Exit(1)
	}

	var result struct {
		Total int             `json:"total"`
		Items []personSummary `json:"items"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		fmt.Fprintf(os.Stderr, "错误: 解析响应失败: %s\n", err)
		os.Exit(1)
	}

	fmt.Printf("搜索 \"%s\" 的结果 (%d 条匹配)\n\n", query, result.Total)

	if result.Total == 0 {
		fmt.Println("未找到匹配的角色。")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "名称\t当前福利\t连续不变\t总批次")
	fmt.Fprintln(w, "────\t────────\t────────\t──────")

	for _, p := range result.Items {
		streak := fmt.Sprintf("%d次", p.UnchangedStreak)
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\n", p.Name, p.CurrentBatch, streak, p.BatchTotal)
	}
	w.Flush()
}

func doDetail(name string) {
	// Get person detail from the remote server
	u := fmt.Sprintf("/api/people/%s?fuzzy=true", url.PathEscape(name))
	data, err := apiGet(u)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %s\n", err)
		os.Exit(1)
	}

	var detail personDetailData
	if err := json.Unmarshal(data, &detail); err != nil {
		fmt.Fprintf(os.Stderr, "错误: 解析响应失败: %s\n", err)
		os.Exit(1)
	}

	person := detail.Summary

	// Display detail
	fmt.Printf("角色详情: %s\n", person.Name)
	fmt.Println("==================")

	prev := person.PreviousBatch
	if prev == "" {
		prev = "-"
	}
	fmt.Printf("当前福利: %s\n", person.CurrentBatch)
	fmt.Printf("上次福利: %s\n", prev)

	if person.NoChange {
		fmt.Printf("状态: 未变化 (连续%d次)\n", person.UnchangedStreak)
	} else if person.PreviousBatch == "" {
		fmt.Printf("状态: 首次记录\n")
	} else {
		fmt.Printf("状态: 已变化\n")
	}

	fmt.Printf("总批次数: %d\n", person.BatchTotal)
	fmt.Printf("最后更新: %s\n", formatTimeFull(person.LastUpdated))

	if len(detail.Batches) > 0 {
		fmt.Println()
		fmt.Println("批次历史:")
		for _, b := range detail.Batches {
			fmt.Printf("  #%d  福利值: %s   时间: %s\n", b.Count, b.OCRText, formatTime(b.CreatedAt))
		}
	}
}

func apiGet(path string) (json.RawMessage, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(serverURL + path)
	if err != nil {
		if strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "connect:") {
			return nil, fmt.Errorf("无法连接到服务器 %s，请确认服务已启动", serverURL)
		}
		return nil, fmt.Errorf("请求失败: %s", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %s", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("服务器返回错误 (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var ar apiResponse
	if err := json.Unmarshal(body, &ar); err != nil {
		return nil, fmt.Errorf("解析响应失败: %s", err)
	}

	if ar.Code != 0 {
		return nil, fmt.Errorf("服务器错误 [%d]: %s", ar.Code, ar.Msg)
	}

	return ar.Data, nil
}

func formatTime(raw string) string {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		// Try with nanoseconds
		t, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return raw
		}
	}
	return t.Format("01-02 15:04")
}

func formatTimeFull(raw string) string {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return raw
		}
	}
	return t.Format("2006-01-02 15:04:05")
}
