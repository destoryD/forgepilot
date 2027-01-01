#!/bin/sh
# Exercise the project's local hook without creating commits or editing config.
set -eu
cd "$(dirname "$0")/.."
check() {
    expected=$1
    message=$2
    if got=$(printf '%s\n' "$message" | sh .githooks/commit-msg /dev/stdin 2>&1); then
        actual=accept
    else
        actual=reject
    fi
    if [ "$actual" != "$expected" ]; then
        printf 'Expected %s, got %s\n%s\n%s\n' "$expected" "$actual" "$message" "$got" >&2
        exit 1
    fi
}
body='背景

设置页面显示过期目录。

改动

切换服务商时取消上一请求。

验证

在浏览器中连续切换两次，确认目录和服务商一致。'
subject='fix(web): 切换服务商时重读模型目录'
check accept "$subject

$body"
check accept "feat(agent)!: 更换默认协议

$body

BREAKING CHANGE: 旧部署需显式指定协议"
check accept "docs(readme): explain the first scan

# 编辑器注释
$body

Refs: #12"
check accept 'fixup! update docs'
check accept 'Revert "support agent settings"

This reverts commit aabbcc.'
for title in 'update' 'fix: 没有范围' 'fix(Web): 范围大写' 'fix(web): ' 'docs(readme):没有空格' 'other(repo): 未定义类型' 'feat(agent)!: 缺少迁移说明'; do
    check reject "$title

$body"
done
check reject "$subject"
check reject "$subject
$body"
check reject "$subject

背景
测试
改动
测试
验证
# 尚未填写
Refs: #123"
check reject "$subject

验证
测试
改动
测试
背景
测试"
check reject "$(cat .gitmessage)"
printf '%s\n' 'Commit message checks passed.'
