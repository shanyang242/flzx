package security

import "errors"

const telegramPurpose = "FLZX/Telegram/bot-token/v1"

func SealTelegramToken(master, token string) ([]byte, error) {
	if master == "" || token == "" {
		return nil, errors.New("通知密钥未配置")
	}
	aead, err := purposeCipher(master, telegramPurpose)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, []byte(token), []byte(telegramPurpose)), nil
}

func OpenTelegramToken(master string, data []byte) (string, error) {
	if master == "" {
		return "", errors.New("通知密钥未配置")
	}
	aead, err := purposeCipher(master, telegramPurpose)
	if err != nil {
		return "", err
	}
	b, err := aead.Open(nil, nil, data, []byte(telegramPurpose))
	return string(b), err
}
