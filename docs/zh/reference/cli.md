---
title: "命令行"
description: "mistgate 和 mistgate-node 的所有命令及其标志、环境变量、默认值和示例。"
meta:
  二进制文件: "mistgate 和 mistgate-node"
  标志: "一个或两个连字符"
  帮助: "<command> -h"
---

- **两个二进制文件。** `mistgate` 是面板，`mistgate-node` 是节点 Agent。两者都先接收命令，再接收标志。
- **标志优先于变量。** 许多标志可以回退到环境变量；命令行中给出的标志优先。
- **命令帮助。** `<command> -h` 会显示该命令的标志。

Mistgate 有两个二进制文件：`mistgate` 是面板，`mistgate-node` 是节点 Agent。两者都先接收命令，再接收标志。标志可以使用一个或两个连字符（`-data-dir` 或 `--data-dir`）；本页统一使用两个连字符。`<command> -h` 会显示该命令的标志。

许多标志可以回退到环境变量。命令行中给出的标志优先于环境变量。`serve` 和 `setup` 的所有标志与环境变量，以及数据目录布局，也见[配置](configuration.md)。

*去哪里*

## 本页的各部分

- [面板命令](cli/panel.md)：面板的全部命令：serve、setup、backup、auth、admin-address、mcp、release、edge 和 version
- [节点 Agent 命令](cli/node.md)：节点 Agent 的全部命令及其标志和环境变量

## 后续阅读

- [配置](configuration.md)：serve 和 setup 的标志，数据目录
- [安装面板](../getting-started/install-panel.md)：命令的实际用法
- [管理 API](api.md)：用脚本完成同样的事
