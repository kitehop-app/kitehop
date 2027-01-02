import {useEffect, useRef, useState, type ReactNode} from 'react'
import {useAPI} from './live'
import {client,restoreNotice,type Status, type Packet} from './api'
import {describe, useT} from './language'
import {OpticalCode,OpticalReader} from './OpticalCode'
import {Icon} from './art'

export function Modal({title, close, children,busy}: {title: string, close: () => void, children: ReactNode,busy?:boolean}) {
  const ref = useRef<HTMLDialogElement>(null)
  const t = useT()
  useEffect(() => {
    const el = ref.current!
    el.showModal()
    return () => el.close()
  }, [])
  return <dialog ref={ref} onCancel={e => { e.preventDefault(); if(!busy) close() }} aria-labelledby="dialog-title">
    <header><h2 id="dialog-title">{title}</h2><button type="button" className="icon" aria-label={t('Close','关闭')} disabled={busy} onClick={close}><Icon name="close"/></button></header>
    {children}
  </dialog>
}

// One native input keeps paste, undo, selection and form validation intact.
// The six visual slots mirror its selection instead of running six editors.
function PairingDigits(){
  const [value,setValue]=useState('')
  const [[start,end],range]=useState([0,0])
  const sync=(field:HTMLInputElement)=>range([field.selectionStart??0,field.selectionEnd??0])
  return <span className="digit-field">
    <input className="digits" name="digits" inputMode="numeric" dir="ltr" autoFocus autoComplete="off"
      maxLength={6} pattern="[0-9]{6}" required value={value}
      onSelect={e=>sync(e.currentTarget)}
      onPaste={e=>{
        const pasted=e.clipboardData.getData('text').replace(/[\s-]/g,'')
        if(!/^[0-9]{6}$/.test(pasted))return
        e.preventDefault()
        const field=e.currentTarget
        field.setRangeText(pasted,0,field.value.length,'end')
        setValue(pasted)
        sync(field)
      }}
      onChange={e=>{
        const field=e.currentTarget
        const clean=field.value.replace(/[^0-9]/g,'')
        if(clean!==field.value){
          const pos=field.value.slice(0,field.selectionStart??0).replace(/[^0-9]/g,'').length
          field.value=clean
          field.setSelectionRange(pos,pos)
        }
        setValue(clean)
        sync(field)
      }}
      onPointerDown={e=>{
        if(e.button!==0||e.shiftKey)return
        const input=e.currentTarget
        const bounds=input.getBoundingClientRect()
        const index=Math.min(value.length,Math.floor(6*Math.max(0,e.clientX-bounds.left)/bounds.width))
        e.preventDefault()
        input.focus()
        input.setSelectionRange(index,Math.min(value.length,index+1))
        sync(input)
      }}/>
    <span aria-hidden="true">{Array.from({length:6},(_,i)=>
      <span key={i} className={start===end?i===Math.min(start,5)?'active':'':i>=start&&i<end?'marked':''}>{value[i]}</span>)}</span>
  </span>
}

export type Mode = 'add'|'join'|'rejoin'
export type PairResult = {kind:'abandoned'} | {kind:'connected', name?:string,restore?:ReturnType<typeof restoreNotice>}
interface PairProps {
  mode: Mode
  active: boolean
  status: Status
  scope?: string
  close: () => void
  complete: (result: PairResult) => void
}

export function Pair({mode, active, status, scope, close, complete}: PairProps) {
  const t = useT()
  const current=useAPI()
  const {get,action,stream}=scope?client(scope):current
  const [history,setHistory]=useState<'new'|'all'>()
  const controller = useRef<AbortController | null>(null)
  const [event, setEvent] = useState<Packet>()
  const [code, setCode] = useState('')
  const manualEntry=useRef<HTMLDetailsElement>(null)
  const [manual,setManual]=useState(false)
  const [address, setAddress] = useState('')
  const [addresses, setAddresses] = useState<string[]>([])
  const [error, setError] = useState<unknown>()
  const [delay, setDelay] = useState(false)
  const [abandon, setAbandon] = useState(false)
  const adding = mode === 'add'
  const recovery = mode === 'rejoin'
  const pending = recovery ? status.rejoin_pending : status.pending
  const title = status.verifying?t('Verify this computer','需要重新验证'):adding ? t('Add a device','添加设备') : recovery ? t('Re-pair this computer','重新配对这台电脑') : t('Join from this computer','从这台电脑加入')
  useEffect(() => () => controller.current?.abort(), [])

  function fail(err: unknown) {
    if (!controller.current?.signal.aborted) {
      controller.current?.abort()
      setError(err)
      setCode('')
    }
  }
  async function begin() {
    if (controller.current || !active || (adding&&!history)) return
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
      if (adding && history) {
        input.history=history
        if (!status.grouped) await action('init', signal, {})
        void get<{addresses:string[]}>('addresses',signal).then(r => {
          if (!signal.aborted) setAddresses(r.addresses || [])
        }).catch(() => {})
      } else if (!pending && manualEntry.current?.open && address.trim()) input.address = address.trim()
      for await (const packet of stream(adding ? "pair-device" : mode, signal, input)) {
        if (signal.aborted) return
        if (packet.type === 'added' || packet.type === 'joined') {
          complete({kind:'connected', name:packet.name,restore:adding?restoreNotice(packet):undefined})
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
  const startLabel = pending ? t('Resume pairing','继续配对') : adding ? t('Start pairing','开始配对') : manual&&address.trim()?t('Connect','连接'):t('Find nearby device','查找附近设备')
  const step=!event?0:['matched','confirm','sent'].includes(event.type)?2:1
  // Keep an in-flight pairing alive for its terminal event, but do not
  // submit an old confirmation if a different window switched identity.
  if (!active && (!event || event.prompt || event.type === 'code')) return <Modal title={title} close={cancel}>
    <p role="alert">{describe(Error('rejoin_state'),t)}</p>
    <footer><button className="button" onClick={cancel}>{t('Close','关闭')}</button></footer>
  </Modal>
  return <Modal title={title} close={cancel}>
    {!recovery&&!pending&&!error&&<ol className="pair-progress">
      {[adding?t('History','历史范围'):t('Get ready','准备'),t('Pairing code','配对码'),t('Confirm','确认')].map((label,i)=>
        <li key={i} aria-current={i===step?'step':undefined} className={i<step?'done':''}>
          <i>{i<step?<Icon name="check" size={13}/>:i+1}</i>{label}
        </li>)}
    </ol>}
    {error ? <><p role="alert">{describe(error,t)}</p><footer><button className="button" onClick={cancel}>{t('Close','关闭')}</button></footer></> :
    !event ? <form onSubmit={e => {e.preventDefault();void begin()}}>
      {abandon ? <p>{t('Abandon this attempt? Your history will stay here. Check the other device and remove any unused entry.', '放弃这次配对？本机历史不变。请在另一台设备检查并移除多余的设备记录。')}</p> : <>
        {status.verifying&&<p>{t('After upgrading or moving, verify once with a paired device. Sync and clipboard sharing are paused. On that device, choose which history and groups to restore, and whether to replace the old computer or keep both.','升级或换机后需验证一次，同步和剪贴板接力已暂停。请在已配对设备上选择要恢复的历史和设备组，并确认替换旧电脑或保留两台。')}</p>}
        {recovery && <p>{t('Only after pairing succeeds will your old history become read-only on this computer. It will not sync to other devices. Their copies may sync back. Canceling, timing out or failing keeps your current history intact.', '配对成功后，旧历史会保留，但只能在本机查看，不会同步到其他设备。其他设备已有的消息仍可能同步回来。取消、超时或失败时，原来的连接和历史不变。')}</p>}
        <p>{pending ? t('Check the previous attempt. If it succeeded, this computer will finish connecting.', '查询上次的配对结果。如果已成功，这台电脑会完成连接。') :
          adding ? t('Connect both devices to the same network. Choose what to share, then start pairing.', '将两台设备连到同一网络。选择要同步的内容后，点「开始配对」。') :
          t('On the other device, choose “Add a device” then “Start pairing”. Keep it open while KiteHop searches the same network.', '在另一台设备上点「添加设备」→「开始配对」。保持页面打开，KiteHop 会在同一网络中查找它。')}</p>
        {adding&&<fieldset className="history-options">
          <legend>{t('Share history from “All devices”?','同步“所有设备”的历史吗？')}</legend>
          <p>{t('The new device joins All devices. Other device groups need a separate invitation.','新设备会加入“所有设备”。其他设备组需要单独邀请。')}</p>
          {(['new','all'] as const).map(option=><label key={option}>
            <input type="radio" name="history" checked={history===option} required onChange={()=>setHistory(option)}/>
            <span>{option==='new'?t('New messages only','仅接收新消息'):t('All available history','同步可用历史')}
              <small>{option==='new'?t('Messages and files sent after joining','仅包含加入后的消息和文件'):t('Includes earlier messages, photos and files','包括已有的消息、照片和文件')}</small>
            </span>
          </label>)}
          {history==='new'&&<p>{t('Update KiteHop on your other devices too. Older versions cannot verify this choice and will refuse to sync.',
            '请同时更新其他设备上的 KiteHop。旧版本无法识别这项授权，会拒绝同步。')}</p>}
        </fieldset>}
        {!adding && !pending && <details ref={manualEntry} className="manual-pair" open={manual} onToggle={e=>setManual(e.currentTarget.open)}>
          <summary>{t('Enter an address manually','手动输入地址')}</summary>
          <label>{t('Address shown on the other device','另一台设备上显示的地址')}
            <input type="text" value={address} onChange={e=>setAddress(e.target.value)} autoComplete="off"
              spellCheck={false} maxLength={512} placeholder={t('Address and port','地址和端口')}/>
          </label>
        </details>}
        {status.fallback && <p className="warning">{t('The system keyring is unavailable. Keys are stored in unencrypted files accessible to your user.', '系统凭据库不可用，密钥将保存在仅当前用户可读的未加密文件中。')}</p>}
      </>}
      <footer>
        {pending && recovery && !abandon && <button type="button" className="quiet danger" onClick={()=>setAbandon(true)}>{t('Abandon…','放弃…')}</button>}
        <button type="button" className="button" onClick={cancel}>{t('Cancel','取消')}</button>
        <button className={'button '+(abandon?'destructive':'primary')} type="submit" disabled={adding&&!history}>{abandon?t('Abandon','放弃'):startLabel}</button>
      </footer>
    </form> :
    <div aria-live="polite" className="pair-step">
      {event.type === 'digits' ? <form onSubmit={e => {e.preventDefault();answer(new FormData(e.currentTarget).get('digits') as string)}}>
        <OpticalReader key={event.prompt} submit={answer}/>
        <label>{t('Enter the six digits shown on the other device.', '输入另一台设备上显示的 6 位数字。')}
          <PairingDigits/>
        </label>
        <footer><button type="button" className="button" onClick={cancel}>{t('Cancel','取消')}</button><button className="button primary">{t('Check digits','核对数字')}</button></footer>
      </form> : event.type === 'matched' ? <>
        <p>{t('Digits match. Continue here, then confirm on the other device.', '数字一致。在这里继续，然后到另一台设备确认。')}</p>
        <footer><button className="button" onClick={cancel}>{t('Cancel','取消')}</button><button className="button primary" onClick={()=>answer('displayed')}>{t('Continue','继续')}</button></footer>
      </> : event.type === 'confirm' ? <>
        <p>{t('Does the other device say the digits match?', '另一台设备是否显示数字一致？')}</p><strong className="code">{code}</strong>
        <footer><button className="button" onClick={()=>answer('n')}>{t('No, cancel','不一致，取消')}</button><button className="button primary" onClick={()=>answer('y')}>{t('Yes, connect','一致，连接')}</button></footer>
      </> : <>
        {event.type === 'code' ? <><p>{t('Scan with your paired device or enter the six digits there.', '用已配对的设备扫码，也可以在那台设备上输入六位数字。')}</p><OpticalCode code={code}/><strong className="code">{code}</strong></> :
         <p>{event.type === 'sent' ? t('Waiting for confirmation…','等待确认…') : pending ? t('Checking the previous attempt…', '正在查询上次配对结果…') : adding ? t('On the other device, choose “Join from this computer” or “Connect to an existing device”. Enter the six digits it shows here.','在另一台设备上选「从这台电脑加入」或「连接已有设备」。看到 6 位数字后，回到这里输入。') : t('Looking for the other device…','正在查找另一台设备…')}</p>}
        {adding && event.type === 'waiting' && addresses.length > 0 && <details className="manual-pair">
          <summary>{t('Can’t find this device?','找不到这台设备？')}</summary>
          <div className="addresses">{t('Enter one of these addresses on the other device.', '在另一台设备上选择「手动输入地址」，填入以下任一地址。')}
            {addresses.map(a=><code key={a}>{a}</code>)}
          </div>
        </details>}
        {delay && event.type === 'waiting' && <p>{t('Check that both devices are on the same network and pairing is open.', '请检查两台设备是否在同一网络，且配对窗口已打开。')}</p>}
        <footer><button className="button" onClick={cancel}>{t('Cancel','取消')}</button></footer>
      </>}
    </div>}
  </Modal>
}
