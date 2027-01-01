package reviewdata

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
)

const tradeKey = "trade-ledger.key"

// PrepareReview keeps the private signing material in the same offline
// snapshot as its ledger. Only an empty directory can receive a new key.
// Existing tenants cannot acquire the other project's actors by restarting.
func (s *Store) PrepareReview(trade bool) (string, error) {
	if err := s.Prepare(); err != nil {
		return "", err
	}
	files, err := s.files(active)
	if err != nil {
		return "", err
	}
	const path = active + "/" + tradeKey
	for _, info := range files {
		if info.relative != tradeKey {
			continue
		}
		if !trade {
			return "", errors.New("当前是进销存演示库，请使用进销存入口，或先归档当前数据")
		}
		if info.Size() != 64 {
			return "", errors.New("进销存签名文件无效，拒绝更换已有账本的密钥")
		}
		key, err := s.root.ReadFile(path)
		if err != nil {
			return "", err
		}
		if decoded, err := hex.DecodeString(string(key)); err != nil || len(decoded) != 32 {
			return "", errors.New("进销存签名文件无效，请恢复完整快照")
		}
		return string(key), nil
	}
	if !trade {
		return "", nil
	}
	if len(files) != 0 {
		return "", errors.New("当前数据没有进销存签名文件，请先归档采购演示库，或恢复完整的进销存快照")
	}
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	key := hex.EncodeToString(buf[:])
	f, err := s.root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(key)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", errors.Join(err, s.root.Remove(path))
	}
	return key, nil
}
