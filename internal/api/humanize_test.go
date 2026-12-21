package api

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
)

func TestHumanizeErrorCloudAndExtract(t *testing.T) {
	if got := humanizeError(&cloudExtractError{HTTPStatus: http.StatusUnprocessableEntity, ExtractStatus: "password", Message: "压缩包需要密码或密码错误"}); !strings.Contains(got, "密码") {
		t.Errorf("password: %q", got)
	}
	cause := &p115.AdapterError{Code: "REMOTE_RATE_LIMIT", RemoteCode: "429"}
	if got := humanizeError(&cloudExtractError{HTTPStatus: http.StatusTooManyRequests, Message: cause.Error(), Cause: cause}); !strings.Contains(got, "限流") {
		t.Errorf("cause: %q", got)
	}
	if got := humanizeError(extract.ErrPasswordOrCorrupt); !strings.Contains(got, "密码") {
		t.Errorf("extract sentinel: %q", got)
	}
	if got := humanizeError(errors.New("PASSWORD_OR_CORRUPT_ARCHIVE (ERROR: Wrong password)")); !strings.Contains(got, "密码") {
		t.Errorf("7zz stderr: %q", got)
	}
	if got := humanizeErrorText("启动云端解压失败：REMOTE_REJECTED (remote=51012)"); !strings.Contains(got, "51012") || !strings.Contains(got, "已有文件正在解压") {
		t.Errorf("51012 text: %q", got)
	}
}
