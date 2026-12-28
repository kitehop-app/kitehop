import {createContext, useContext} from 'react'

export const Language = createContext(false)
export function useT() {
  const zh = useContext(Language)
  return (en: string, cn: string) => zh ? cn : en
}
const errors: Record<string, [string, string]> = {
  name: ['Choose a short name without control characters.', '请使用不含控制字符的简短名称。'],
  duplicate_chat: ['This chat is already on this computer. Switch to it to continue.', '这台电脑已有这个聊天，请从侧栏切换。'],
  chat_required: ['Choose a chat first.', '请先选择聊天。'],
  relay_clipboard:['Couldn’t read the clipboard. Paste directly into the box instead.','未能读取剪贴板，请在输入框里直接粘贴。'],
  relay_copy:['Couldn’t copy to the clipboard. Please try again.','未能复制到剪贴板，请重试。'],
  relay_unavailable:['That device is no longer connected.','设备已断开连接。'],
  relay_busy:['The other device is busy. Try again shortly.','对方设备正忙，请稍后再试。'],
  relay_invalid:['Choose plain text or a PNG image.','请选择纯文本或 PNG 图片。'],
  relay_large:['Send up to 1 MiB of text or a 4 MiB PNG.','文字不能超过 1 MiB，PNG 图片不能超过 4 MiB。'],
  relay_expired:['This clipboard item has expired.','这条接力已过期。'],
  relay_unconfirmed:['Delivery unconfirmed. Check the other device before trying again.','未能确认送达，请先查看对方设备再决定是否重发。'],
  session: ['Open KiteHop again to start a new session.', '请重新打开 KiteHop 以开始新会话。'],
  input: ['Check your input and try again.', '请检查输入内容后重试。'],
  storage: ['Check disk space and the system keyring.', '请检查磁盘空间和系统凭据库。'],
  not_found: ['This message is no longer available.', '这条消息已不可用。'],
  busy: ['Another pairing is in progress. Finish it first.', '已有配对正在进行，请先完成。'],
  expired: ['This pairing has expired. Start again on both computers.', '配对已过期，请在两台电脑上重新开始配对。'],
  address: ['Enter a valid host or IP address and port.', '请输入有效的主机名或 IP 地址和端口。'],
  text: ['Send up to 1 MiB of text at a time.', '每条文字消息最多 1 MiB。'],
  pending: ['Keep the other computer online and check the pairing result.', '请保持另一台电脑在线，查询上次配对结果。'],
  mismatch: ['Pairing stopped. Do not confirm on the other computer.', '配对未完成，请勿在另一台电脑上确认。'],
  join: ['Pairing failed. Start again on both computers and use new digits.', '配对失败，请在两台电脑上重新配对并使用新的数字。'],
  membership: ['Check which devices still have access.', '请检查设备是否仍有权限。'],
  rejoin_state: ['The device status changed. Check My devices before trying again.', '设备状态已变化，请查看“我的设备”后重试。'],
  rejoin_peer: ['Choose a trusted computer that still has access.', '请选择一台仍有权限的可信电脑。'],
  rejoin_pending: ['Re-pairing is pending. Your history is unchanged.', '重新配对待确认，原来的历史不变。'],
  rejoin_failed: ['Re-pairing failed. Your history is unchanged.', '重新配对失败，原来的历史不变。'],
  clipboard: ['Clipboard unavailable. Select and copy the text manually.', '剪贴板不可用，请选中文字手动复制。'],
}
export function describe(error: unknown, t: ReturnType<typeof useT>) {
  const entry = error instanceof Error && errors[error.message]
  return entry ? t(...entry) : t('Cannot reach KiteHop. Check that the service is running.', '无法连接 KiteHop，请检查后台服务是否正在运行。')
}
