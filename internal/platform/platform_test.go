package platform

import (
	"strings"
	"testing"
)

// IQD-WIN-004: имя pipe исполнителя детерминировано, привязано к dataDir (регистронезависимо).
func TestExecutorPipeName(t *testing.T) {
	a := executorPipeName(`C:\Users\Alice\AppData\Local\IQDeployMCP`)
	b := executorPipeName(`c:/users/alice/appdata/local/iqdeploymcp`)
	if a != b {
		t.Fatalf("имя pipe должно быть регистронезависимым: %q != %q", a, b)
	}
	if !strings.HasPrefix(a, `\\.\pipe\iqd-executor-`) {
		t.Fatalf("префикс pipe: %q", a)
	}
	if a == executorPipeName(`C:\Users\Bob\AppData\Local\IQDeployMCP`) {
		t.Fatal("разные каталоги данных должны давать разные pipe")
	}
}

// IQD-WIN-006: DSN SQLite на Linux — прежняя строка, на Windows — корректный file:/// URI.
func TestSQLiteDSN(t *testing.T) {
	unix := sqliteDSN("/var/lib/iqd/ledger.sqlite", false)
	want := "file:/var/lib/iqd/ledger.sqlite?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	if unix != want {
		t.Fatalf("unix DSN изменён:\n got %q\nwant %q", unix, want)
	}
	win := sqliteDSN(`C:\Users\Alice\AppData\Local\IQDeployMCP\ledger.sqlite`, true)
	if !strings.HasPrefix(win, "file:///C:/Users/Alice/AppData/Local/IQDeployMCP/ledger.sqlite?") {
		t.Fatalf("windows DSN: %q", win)
	}
	if !strings.Contains(win, "_pragma=journal_mode(WAL)") {
		t.Fatalf("windows DSN без pragma: %q", win)
	}
}

// IQD-WIN-005: SDDL protected DACL — только пользователь, SYSTEM, Администраторы.
func TestPrivateSDDL(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1001"
	file := privateSDDL(sid, false)
	if !strings.HasPrefix(file, "D:P") {
		t.Fatalf("DACL должен быть protected (D:P): %q", file)
	}
	for _, want := range []string{"(A;;GA;;;" + sid + ")", "(A;;GA;;;SY)", "(A;;GA;;;BA)"} {
		if !strings.Contains(file, want) {
			t.Fatalf("в SDDL файла нет %q: %q", want, file)
		}
	}
	if strings.Contains(file, "OICI") {
		t.Fatalf("файл не должен наследовать ACE потомкам: %q", file)
	}
	dir := privateSDDL(sid, true)
	for _, want := range []string{"(A;OICI;GA;;;" + sid + ")", "(A;OICI;GA;;;SY)", "(A;OICI;GA;;;BA)"} {
		if !strings.Contains(dir, want) {
			t.Fatalf("в SDDL каталога нет %q: %q", want, dir)
		}
	}
}
