package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/domainry/domainry-runtime/examples/inventory/trade"
	"github.com/domainry/domainry-runtime/examples/procurement/reviewdata"
	"github.com/domainry/domainry-runtime/pkg/coderuntime"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func runReview(args []string, out, diagnostics io.Writer) int {
	withStock := os.Getenv("REVIEW_PROJECT") == "trade"
	serve := func() int {
		modelPath := "model.json"
		if withStock {
			path, err := writeTradeModel()
			if err != nil {
				fmt.Fprintln(diagnostics, err)
				return 1
			}
			defer os.Remove(path)
			modelPath = path
		}
		return runtimehost.RunCommand(args, out, diagnostics, localOptions(os.Getenv("AUTH_DEFAULT_PASSWORD"), modelPath, withStock))
	}
	// Delegate only commands that cannot serve requests. Go's flag parser
	// treats a bare "--" as an empty command line, which would bypass the lock.
	if len(args) > 0 {
		switch args[0] {
		case "check", "-h", "--help", coderuntime.WorkerArgument:
			return serve()
		case "reset", "restore", "snapshots":
		default:
			fmt.Fprintln(diagnostics, "未知演示命令。")
			return 2
		}
	}
	dir, err := filepath.Abs("../../.artifacts/procurement-review")
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 1
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir || os.Getenv("APP_DB_PATH") != filepath.Join(dir, "data", "runtime.db") ||
		os.Getenv("UPLOAD_DIR") != filepath.Join(dir, "data", "uploads") {
		fmt.Fprintln(diagnostics, "请通过采购样例启动脚本使用固定的演示数据库和附件目录。")
		return 2
	}
	store, err := reviewdata.Open(dir)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 1
	}
	defer store.Close()
	if len(args) > 0 {
		if err := manageData(store, args, out); err != nil {
			fmt.Fprintln(diagnostics, err)
			return 1
		}
		return 0
	}
	key, err := store.PrepareReview(withStock)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 1
	}
	if withStock {
		if err := os.Setenv("RUNTIME_LEDGER_SIGNING_KEY", key); err != nil {
			fmt.Fprintln(diagnostics, "无法设置本地账本签名密钥")
			return 1
		}
		fmt.Fprintln(out, "进销存验收  http://127.0.0.1:8196")
	} else {
		fmt.Fprintln(out, "采购验收  http://127.0.0.1:8196")
	}
	return serve()
}

func writeTradeModel() (string, error) {
	source, err := trade.Model()
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp("", "trade-*.json")
	if err != nil {
		return "", err
	}
	_, err = file.WriteString(source)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", errors.Join(err, os.Remove(file.Name()))
	}
	return file.Name(), nil
}

func manageData(store *reviewdata.Store, args []string, out io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "reset":
		id, err := store.Reset()
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "原演示已归档，下次启动将重新初始化。快照编号", id)
	case len(args) == 1 && args[0] == "snapshots":
		ids, err := store.Snapshots()
		if err != nil {
			return err
		}
		for _, id := range ids {
			fmt.Fprintln(out, id)
		}
	case len(args) == 2 && args[0] == "restore":
		if err := store.Restore(args[1]); err != nil {
			return err
		}
		fmt.Fprintln(out, "已恢复演示数据，下次启动继续原有审批。")
	default:
		return errors.New("请使用 reset、snapshots 或 restore 加完整快照编号")
	}
	return nil
}
