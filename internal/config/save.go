// P1 remote-web-prd §3.5 运行时添加/删除主机持久化(2026-12-22  新要求):
// TUI 内添加/删除的远程主机写回磁盘, 重启仍在。
// 落点: 重写 config.yml 的 hosts 段(yaml.Node 保留其它字段/注释); 原子写; 0600(含 token, 不落日志)。
package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// SaveHosts 把 hosts 列表写回 path 指向的 config.yml 的 hosts 段:
// 只替换 hosts, 其它字段与注释经 yaml.Node 原样保留; path 为空 → 写用户配置目录默认路径
// (os.UserConfigDir()/decktop/config.yml, 不存在则创建)。文件本身是新建/空文件时写入完整可读 YAML。
func SaveHosts(path string, hosts []Host) error {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		path = filepath.Join(dir, "decktop", "config.yml")
	}
	// 读旧文件成 yaml.Node(保留注释/字段序)
	var doc yaml.Node
	if data, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return errors.New("现有配置不是合法 YAML, 未改动: " + err.Error())
		}
	}
	var mapping *yaml.Node
	switch {
	case doc.Kind == 0:
		doc.Kind = yaml.DocumentNode
		mapping = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		doc.Content = []*yaml.Node{mapping}
	case doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 && doc.Content[0].Kind == yaml.MappingNode:
		mapping = doc.Content[0]
	default:
		return errors.New("现有配置顶层不是 mapping, 未改动")
	}

	// 构建 hosts 序列(空列表也写 `hosts: []`)
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, h := range hosts {
		item := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		addKV := func(k, v string) {
			item.Content = append(item.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k},
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v})
		}
		addKV("name", h.Name)
		addKV("addr", h.Addr)
		if h.Token != "" {
			addKV("token", h.Token)
		}
		seq.Content = append(seq.Content, item)
	}

	// 找已有 hosts 键: mapping.Content 是 [k1,v1,k2,v2,...] 交替
	replaced := false
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == "hosts" {
			mapping.Content[i+1] = seq
			replaced = true
			break
		}
	}
	if !replaced {
		mapping.Content = append(mapping.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "hosts"}, seq)
	}

	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// 原子写: 同目录 tmp(0600) + rename; 含 token 不落日志。
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
