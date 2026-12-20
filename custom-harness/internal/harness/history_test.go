package harness

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHistoryReadBounds(t *testing.T) {
	e := logFrom(WithExecutionLog(t.Context(), "private-key"))
	body := `{"body":"` + strings.Repeat("가", 8000) + ` LAST private-key","token":"hidden"}`
	e.toolOutput(2, body, nil)
	e.toolOutput(3, "failed", errSource)
	reader := e.historyReader()
	out, err := reader.Call(t.Context(), `{"ref":"S2","query":"last","offset":0}`)
	if err != nil || !strings.Contains(out, "LAST") || strings.Contains(out, "private-key") || strings.Contains(out, "hidden") || !utf8.ValidString(out) {
		t.Fatal(err, out)
	}
	for _, args := range []string{`{"ref":"S3"}`, `{"ref":"S2","offset":-1}`, `{"ref":"S2","offset":10}`, `{"ref":"S2","query":"missing"}`, `{"ref":"S2","offset":0}`} {
		if _, err := reader.Call(t.Context(), args); err == nil {
			t.Fatal(args)
		}
	}
	other := logFrom(WithExecutionLog(t.Context()))
	if _, err := other.historyReader().Call(t.Context(), `{"ref":"S2"}`); err == nil {
		t.Fatal("cross-job access")
	}
	e.retained = maxLogBytes - 4
	e.toolOutput(4, "가나다", nil)
	if last := e.results["S4"]; last.body != "가" || !last.truncated || e.retained > maxLogBytes {
		t.Fatal(last)
	}
}

func TestPageMainAndSearch(t *testing.T) {
	html := "<nav>" + strings.Repeat("menu", 2000) + "</nav><main><article><header>제목</header><div hidden>fake</div><p>재고 확인 중</p></article></main><footer>tail</footer>"
	if text := pageText(strings.NewReader(html)); text != "제목 재고 확인 중" {
		t.Fatal(text)
	}
	body := strings.Repeat("한", 3000) + " Nekrosor " + strings.Repeat("글", 3000)
	for _, focus := range []string{"nekrosor", "Necrons Nekrosor"} {
		got := webExcerpt(body, focus)
		if !utf8.ValidString(got) || len(got) > excerptBytes || !strings.Contains(got, "Nekrosor") {
			t.Fatal(focus)
		}
	}
}

func TestLargeOutputNeverFallsBackToFullText(t *testing.T) {
	large := "private-key" + strings.Repeat("가", maxRecordBytes/3+1) + "tail"
	for _, tc := range []string{"record", "bytes", "count", "failure"} {
		t.Run(tc, func(t *testing.T) {
			log := logFrom(WithExecutionLog(t.Context(), "private-key"))
			var err error
			switch tc {
			case "bytes":
				log.retained = maxLogBytes
			case "count":
				for i := 1; i <= maxEntries; i++ {
					log.toolOutput(i, "result", nil)
				}
			case "failure":
				err = errSource
			}
			got := log.toolOutput(999, large, err)
			if len(got) > excerptBytes+160 || !utf8.ValidString(got) || strings.Contains(got, "private-key") || strings.Contains(got, "tail") {
				t.Fatalf("unsafe preview (%d bytes)", len(got))
			}
			result, ok := log.results["S999"]
			if tc == "record" {
				if !ok || !result.truncated || len(result.body) > maxRecordBytes || !log.needsReader || !strings.Contains(got, "truncated: true") {
					t.Fatal("partial record unavailable")
				}
			} else if ok || log.needsReader || !strings.Contains(got, "not retained") {
				t.Fatal("offered an unavailable record")
			}
		})
	}
}
