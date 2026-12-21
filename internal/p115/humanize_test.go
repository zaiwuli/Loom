package p115

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestHumanizeErrorAdapterAndText(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&AdapterError{Code: "REMOTE_RATE_LIMIT", RemoteCode: "429"}, "限流"},
		{&AdapterError{Code: "AUTH_OR_CHALLENGE_REQUIRED", RemoteCode: "99"}, "登录已失效"},
		{&AdapterError{Code: "REMOTE_REJECTED", RemoteCode: "51012", Step: "已有文件正在解压中，请稍后再试"}, "51012"},
		{context.Canceled, "已取消"},
		{context.DeadlineExceeded, "请求超时"},
		{errors.New("unexpected EOF"), "连接中断"},
		{errors.New("invalid json"), "请求数据格式不正确"},
		{errors.New("no such file or directory"), "不存在"},
		{errors.New("permission denied"), "没有访问权限"},
		{errors.New("exit status 2"), "退出码 2"},
		{errors.New("115 离线提交失败：REMOTE_RATE_LIMIT (remote=429)"), "115 离线提交失败：115 接口请求过于频繁"},
		{errors.New("已加入离线队列"), "已加入离线队列"},
	}
	for _, c := range cases {
		got := HumanizeError(c.err)
		if !strings.Contains(got, c.want) {
			t.Errorf("HumanizeError(%v) = %q, want contains %q", c.err, got, c.want)
		}
	}
	if HumanizeError(nil) != "" {
		t.Error("nil error should humanize to empty")
	}
}
