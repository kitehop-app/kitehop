import {createContext, useContext} from 'react'

export const Language = createContext(false)
export function useT() {
  const zh = useContext(Language)
  return (en: string, cn: string) => zh ? cn : en
}
const errors: Record<string, [string, string]> = {
  name: ['Choose a short name without control characters.', '请使用不含控制字符的简短名称。'],
  duplicate_chat: ['This device group is already on this computer. Switch to it to continue.', '这台电脑已有这个设备组，请从侧栏切换。'],
  chat_required: ['Choose a device group first.', '请先选择设备组。'],
  session: ['Open KiteHop again to start a new session.', '请重新打开 KiteHop 以开始新会话。'],
  input: ['Check your input and try again.', '请检查输入内容后重试。'],
  storage: ['Check disk space and the system keyring.', '请检查磁盘空间和系统凭据库。'],
  not_found: ['This message is no longer available.', '这条消息已不可用。'],
  busy: ['Another pairing is in progress. Finish it first.', '已有配对正在进行，请先完成。'],
  expired: ['This pairing has expired. Start again on both devices.', '配对已过期，请在两台设备上重新开始配对。'],
  address: ['Enter a valid host or IP address and port.', '请输入有效的主机名或 IP 地址和端口。'],
  text: ['Send up to 1 MiB of text at a time.', '每条文字消息最多 1 MiB。'],
  pending: ['Keep the other device online and check the pairing result.', '请保持另一台设备在线，查询上次配对结果。'],
  mismatch: ['Pairing stopped. Do not confirm on the other device.', '配对未完成，请勿在另一台设备上确认。'],
  join: ['Pairing failed. Start again on both devices and use new digits.', '配对失败，请在两台设备上重新配对并使用新的数字。'],
  membership: ['Check which devices still have access.', '请检查设备是否仍有权限。'],
  verification_pending: ['Waiting for confirmation. Keep both devices online and check again.','正在等待确认，请保持两台设备在线，稍后重试。'],
  rejoin_state: ['The device status changed. Check My devices before trying again.', '设备状态已变化，请查看“我的设备”后重试。'],
  rejoin_peer: ['Choose a trusted device that still has access.', '请选择一台仍有权限的可信设备。'],
  rejoin_pending: ['Re-pairing is pending. Your history is unchanged.', '重新配对待确认，原来的历史不变。'],
  rejoin_failed: ['Re-pairing failed. Your history is unchanged.', '重新配对失败，原来的历史不变。'],
  clipboard: ['Clipboard unavailable. Select and copy the text manually.', '剪贴板不可用，请选中文字手动复制。'],
}
export function describe(error: unknown, t: ReturnType<typeof useT>) {
  const entry = error instanceof Error && errors[error.message]
  return entry ? t(...entry) : t('Cannot reach KiteHop. Check that the service is running.', '无法连接 KiteHop，请检查后台服务是否正在运行。')
}
