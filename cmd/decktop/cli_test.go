// CLI 解析单测: flag 位置无关(GNU 置换); `--` 转义; 未知 flag 报错。
// 约束对照: flag 位置无关(GNU 置换); `--` 转义; 未知 flag 报错; 既有写法零回归。
package main

import (
	"bytes"
	"errors"
	"flag"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseCLIFlagsAfterCommand(t *testing.T) {
	// 用户原例: 命令在前, flag 在后。
	var out bytes.Buffer
	o, pos, err := parseCLI([]string{"/home/user/demo-app", "-agent", "-listen", "0.0.0.0:7575", "-token", "111111"}, &out)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !o.agent || o.listen != "0.0.0.0:7575" || o.token != "111111" {
		t.Fatalf("flag 未识别: %+v", o)
	}
	if !reflect.DeepEqual(pos, []string{"/home/user/demo-app"}) {
		t.Fatalf("位置参数错: %v", pos)
	}
}

func TestParseCLIFlagsAnywhere(t *testing.T) {
	var out bytes.Buffer
	// flag 夹在命令之间 + 等号写法 + 单横线。
	o, pos, err := parseCLI([]string{"htop", "-agent", "journalctl -f", "--listen=0.0.0.0:7575", "-i", "2s", "-token=SECRET",
		"-c", "/tmp/x.yml"}, &out)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !o.agent || o.listen != "0.0.0.0:7575" || o.token != "SECRET" || o.cfgPath != "/tmp/x.yml" || o.interval != 2*time.Second {
		t.Fatalf("flag 解析错: %+v", o)
	}
	if !reflect.DeepEqual(pos, []string{"htop", "journalctl -f"}) {
		t.Fatalf("位置参数顺序/内容错: %v", pos)
	}
}

func TestParseCLIBoolFlagNoValue(t *testing.T) {
	var out bytes.Buffer
	// 布尔 flag 不吃下一个位置参数: -agent 后紧跟的命令仍归位。
	o, pos, err := parseCLI([]string{"-agent", "top"}, &out)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !o.agent || !reflect.DeepEqual(pos, []string{"top"}) {
		t.Fatalf("bool flag 误吃参数: %+v pos=%v", o, pos)
	}
	// -agent=true/false 写法。
	o2, _, err := parseCLI([]string{"-agent=false", "x"}, &out)
	if err != nil || o2.agent {
		t.Fatalf("-agent=false 错误: %+v %v", o2, err)
	}
}

func TestParseCLIDashDash(t *testing.T) {
	var out bytes.Buffer
	o, pos, err := parseCLI([]string{"-agent", "--", "-weird", "-listen", "x"}, &out)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !o.agent || o.listen != "" {
		t.Fatalf("`--` 之后不应再解析 flag: %+v", o)
	}
	if !reflect.DeepEqual(pos, []string{"-weird", "-listen", "x"}) {
		t.Fatalf("`--` 之后应全为命令: %v", pos)
	}
}

func TestParseCLIUnknownFlag(t *testing.T) {
	var out bytes.Buffer
	_, _, err := parseCLI([]string{"top", "-agen"}, &out)
	if err == nil || !strings.Contains(err.Error(), "-agen") {
		t.Fatalf("未知 flag 应报错: %v", err)
	}
	if !strings.Contains(out.String(), "用法") {
		t.Fatalf("未知 flag 应打印用法")
	}
}

func TestParseCLIMissingValue(t *testing.T) {
	var out bytes.Buffer
	if _, _, err := parseCLI([]string{"-listen"}, &out); err == nil {
		t.Fatal("-listen 缺值应报错")
	}
}

func TestParseCLIHelp(t *testing.T) {
	var out bytes.Buffer
	_, _, err := parseCLI([]string{"-h"}, &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h 应返回 flag.ErrHelp, got %v", err)
	}
	if !strings.Contains(out.String(), "用法") {
		t.Fatal("-h 应打印用法")
	}
}

// 既有写法零回归: 纯 flag 在前 / 无 flag / 空参数。
func TestParseCLILegacyForms(t *testing.T) {
	var out bytes.Buffer
	o, pos, err := parseCLI([]string{"-c", "x.yml", "-i", "500ms", "a", "b"}, &out)
	if err != nil || o.cfgPath != "x.yml" || o.interval != 500*time.Millisecond || !reflect.DeepEqual(pos, []string{"a", "b"}) {
		t.Fatalf("legacy 形式回归: %+v %v %v", o, pos, err)
	}
	o, pos, err = parseCLI(nil, &out)
	if err != nil || pos != nil || o.agent {
		t.Fatalf("空参数回归: %+v %v %v", o, pos, err)
	}
	o, pos, err = parseCLI([]string{"df -h"}, &out)
	if err != nil || !reflect.DeepEqual(pos, []string{"df -h"}) || o.agent {
		t.Fatalf("带空格命令回归: %+v %v %v", o, pos, err)
	}
}

// v1.3: -version/-tui 新 flag 识别; printVersion 含版本号+构建信息。
func TestVersionAndTuiFlags(t *testing.T) {
	var out bytes.Buffer
	o, pos, err := parseCLI([]string{"-version"}, &out)
	if err != nil || !o.version || len(pos) != 0 {
		t.Fatalf("-version: %+v %v %v", o, err, pos)
	}
	// -tui 与 -agent 并存写法; 布尔 flag 不吃位置参数。
	o2, pos2, err := parseCLI([]string{"-tui", "-agent", "top"}, &out)
	if err != nil || !o2.tui || !o2.agent || len(pos2) != 1 || pos2[0] != "top" {
		t.Fatalf("-tui -agent: %+v %v %v", o2, err, pos2)
	}
	var vb bytes.Buffer
	printVersion(&vb)
	s := vb.String()
	if !strings.Contains(s, "decktop ") || !strings.Contains(s, "commit ") || !strings.Contains(s, "date ") {
		t.Fatalf("printVersion 应含版本+commit+date: %q", s)
	}
}
