import {useEffect, useRef, useState, type ReactNode} from 'react'
import {useAPI} from './live'
import {type Status, type Packet} from './api'
import {describe, useT} from './language'
import {Icon} from './art'

export function Modal({title, close, children}: {title: string, close: () => void, children: ReactNode}) {
  const ref = useRef<HTMLDialogElement>(null)
  const t = useT()
  useEffect(() => {
    const el = ref.current!
    el.showModal()
    return () => el.close()
  }, [])
  return <dialog ref={ref} onCancel={e => { e.preventDefault(); close() }} aria-labelledby="dialog-title">
    <header><h2 id="dialog-title">{title}</h2><button type="button" className="icon" aria-label={t('Close','关闭')} onClick={close}><Icon name="close"/></button></header>
    {children}
  </dialog>
}

export type Mode = 'add'|'join'|'rejoin'
export type PairResult = {kind:'abandoned'} | {kind:'connected', name?:string}
interface PairProps {
  mode: Mode
  active: boolean
  status: Status
  close: () => void
  complete: (result: PairResult) => void
}

export function Pair({mode, active, status, close, complete}: PairProps) {
  const t = useT()
  const {get,action,stream}=useAPI()
  const controller = useRef<AbortController | null>(null)
  const [event, setEvent] = useState<Packet>()
  const [code, setCode] = useState('')
  const [address, setAddress] = useState('')
  const [addresses, setAddresses] = useState<string[]>([])
  const [error, setError] = useState<unknown>()
  const [delay, setDelay] = useState(false)
  const [abandon, setAbandon] = useState(false)
  const adding = mode === 'add'
  const recovery = mode === 'rejoin'
  const pending = recovery ? status.rejoin_pending : status.pending
  const title = adding ? t('Add a device','添加设备') : recovery ? t('Re-pair this computer','重新配对这台电脑') : t('Join from this computer','从这台电脑加入')
  useEffect(() => () => controller.current?.abort(), [])

  function fail(err: unknown) {
    if (!controller.current?.signal.aborted) {
      controller.current?.abort()
      setError(err)
      setCode('')
    }
  }
  async function begin() {
    if (controller.current || !active) return
    const ctrl = controller.current = new AbortController()
    const {signal} = ctrl
    setEvent({type:'starting'})
    try {
      const input: Record<string, string> = {}
      if (recovery) {
        input.answer = 'y'
        input.prompt = status.rejoin_token!
        if (abandon) {
          await action('rejoin/abandon', signal, input)
          if (!signal.aborted) complete({kind:'abandoned'})
          return
        }
      }
      if (adding) {
        if (!status.grouped) await action('init', signal, {})
        void get<{addresses:string[]}>('addresses',signal).then(r => {
          if (!signal.aborted) setAddresses(r.addresses || [])
        }).catch(() => {})
      } else if (!pending && address.trim()) input.address = address.trim()
      for await (const packet of stream(mode, signal, input)) {
        if (signal.aborted) return
        if (packet.type === 'added' || packet.type === 'joined') {
          complete({kind:'connected', name:packet.name})
          return
        }
        if (packet.type === 'network') {
          setDelay(true)
          continue
        }
        setDelay(false)
        if (packet.type === 'code') setCode(packet.code!)
        setEvent(packet)
      }
    } catch (err) { fail(err) }
  }
  function answer(value:string) {
    const signal = controller.current!.signal
    if (!active || !event?.prompt || signal.aborted) return
    setEvent({type:'sent'})
    void action('answer',signal,{prompt:event.prompt,answer:value}).catch(fail)
  }

  // Acknowledge a match only after the user has actually seen the notice.
  const cancel = () => { controller.current?.abort(); close() }
  const startLabel = pending ? t('Resume pairing','继续配对') : adding ? t('Start pairing','开始配对') : t('Continue','继续')
  // Keep an in-flight pairing alive for its terminal event, but do not
  // submit an old confirmation if a different window switched identity.
  if (!active && (!event || event.prompt || event.type === 'code')) return <Modal title={title} close={cancel}>
    <p role="alert">{describe(Error('rejoin_state'),t)}</p>
    <footer><button className="button" onClick={cancel}>{t('Close','关闭')}</button></footer>
  </Modal>
  return <Modal title={title} close={cancel}>
    {error ? <><p role="alert">{describe(error,t)}</p><footer><button className="button" onClick={cancel}>{t('Close','关闭')}</button></footer></> :
    !event ? <form onSubmit={e => {e.preventDefault();void begin()}}>
      {abandon ? <p>{t('Abandon this attempt? Your history will stay here. Check the other computer and remove any unused entry.', '放弃这次配对？本机历史不变。请在另一台电脑检查并移除多余的设备记录。')}</p> : <>
        {recovery && <p>{t('Only after pairing succeeds will your old history become read-only on this computer. It will not sync to other devices. Their copies may sync back. Canceling, timing out or failing keeps your current history intact.', '配对成功后，旧历史会保留，但只能在本机查看，不会同步到其他设备。其他设备已有的消息仍可能同步回来。取消、超时或失败时，原来的连接和历史不变。')}</p>}
        <p>{pending ? t('Check the previous attempt. If it succeeded, this computer will finish connecting.', '查询上次的配对结果。如果已成功，这台电脑会完成连接。') :
          adding ? t('Start here, then choose “Join from this computer” on the other computer. Keep both on the same network.', '在这里开始配对，然后在另一台电脑上选择“从这台电脑加入”。两台电脑需连接同一网络。') :
          t('Start “Add a device” on a trusted computer first. KiteHop will look for it on your network.', '请先在可信电脑上选择“添加设备”并开始配对。KiteHop 会在局域网里查找它。')}</p>
        {!adding && !pending && <label>{t('Address (optional)','地址（可选）')}<input type="text" value={address} onChange={e => setAddress(e.target.value)} autoComplete="off" spellCheck={false} maxLength={512} placeholder={t('Find automatically','自动查找')}/></label>}
        {status.fallback && <p className="warning">{t('The system keyring is unavailable. Keys are stored in unencrypted files accessible to your user.', '系统凭据库不可用，密钥将保存在仅当前用户可读的未加密文件中。')}</p>}
      </>}
      <footer>
        {pending && recovery && !abandon && <button type="button" className="quiet danger" onClick={()=>setAbandon(true)}>{t('Abandon…','放弃…')}</button>}
        <button type="button" className="button" onClick={cancel}>{t('Cancel','取消')}</button>
        <button className={'button '+(abandon?'destructive':'primary')} type="submit">{abandon?t('Abandon','放弃'):startLabel}</button>
      </footer>
    </form> :
    <div aria-live="polite" className="pair-step">
      {event.type === 'digits' ? <form onSubmit={e => {e.preventDefault();answer(new FormData(e.currentTarget).get('digits') as string)}}>
        <label>{t('Enter the six digits shown on the other computer.', '输入另一台电脑上显示的 6 位数字。')}
          <input className="digits" name="digits" inputMode="numeric" autoFocus autoComplete="off" maxLength={6} pattern="[0-9]{6}" required placeholder="_ _ _ _ _ _"/>
        </label>
        <footer><button type="button" className="button" onClick={cancel}>{t('Cancel','取消')}</button><button className="button primary">{t('Check digits','核对数字')}</button></footer>
      </form> : event.type === 'matched' ? <>
        <p>{t('Digits match. Continue here, then confirm on the other computer.', '数字一致。在这里继续，然后到另一台电脑确认。')}</p>
        <footer><button className="button" onClick={cancel}>{t('Cancel','取消')}</button><button className="button primary" onClick={()=>answer('displayed')}>{t('Continue','继续')}</button></footer>
      </> : event.type === 'confirm' ? <>
        <p>{t('Does the other computer say the digits match?', '另一台电脑是否显示数字一致？')}</p><strong className="code">{code}</strong>
        <footer><button className="button" onClick={()=>answer('n')}>{t('No, cancel','不一致，取消')}</button><button className="button primary" onClick={()=>answer('y')}>{t('Yes, connect','一致，连接')}</button></footer>
      </> : <>
        {event.type === 'code' ? <><p>{t('Enter these digits on the other computer.', '在另一台电脑上输入这 6 位数字。')}</p><strong className="code">{code}</strong></> :
         <p>{event.type === 'sent' ? t('Waiting for confirmation…','等待确认…') : pending ? t('Checking the previous attempt…', '正在查询上次配对结果…') : adding ? t('Waiting for the other computer to join…','等待另一台电脑加入…') : t('Connecting to the other computer…','正在连接另一台电脑…')}</p>}
        {adding && event.type === 'waiting' && addresses.length > 0 && <div className="addresses">{t('To connect manually, enter one of these addresses there.', '如需手动连接，请在另一台电脑上输入以下任一地址。')}{addresses.map(a=><code key={a}>{a}</code>)}</div>}
        {delay && event.type === 'waiting' && <p>{t('Check that both computers are on the same network and pairing is open.', '请检查两台电脑是否在同一网络，且配对窗口已打开。')}</p>}
        <footer><button className="button" onClick={cancel}>{t('Cancel','取消')}</button></footer>
      </>}
    </div>}
  </Modal>
}
