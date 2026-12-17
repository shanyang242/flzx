export const MIN_PASSWORD_CHARS = 6;
export const MAX_PASSWORD_BYTES = 72;

const utf8Encoder = new TextEncoder();

export function validateNewPassword(
  password: string,
  label = "密码",
): string | null {
  // JS \s includes the BOM. Go also treats U+0085 as whitespace.
  if (/^[\s\u0085]*$/u.test(password)) {
    return `${label}不能为空`;
  }
  if (Array.from(password).length < MIN_PASSWORD_CHARS) {
    return `${label}长度不能少于 ${MIN_PASSWORD_CHARS} 个字符`;
  }
  if (utf8Encoder.encode(password).length > MAX_PASSWORD_BYTES) {
    return `${label}长度不能超过 ${MAX_PASSWORD_BYTES} 个字节`;
  }

  return null;
}
