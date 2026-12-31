import {useEffect,useLayoutEffect,useRef,useState} from 'react'
import {canPair,client,listRestores,reviseRestore,submitRestore,type Chat,type RestoreChoice,type RestoreRequest,type Status} from './api'
import {Icon} from './art'
import {Modal} from './dialog'
import {describe,useT} from './language'
import {useLifetime} from './live'
import './restore.css'

type Translate=ReturnType<typeof useT>
function stateLabel(state:RestoreRequest['state'],t:Translate){
  switch(state){
    case 'choose':return t('Restore a device','恢复设备身份')
    case 'waiting':return t('Restoring…','恢复中…')
    case 'attention':return t('Needs attention','需要处理')
    case 'complete':return t('Restored','已恢复')
  }
}

function reason(code:string|undefined,t:Translate){
  switch(code){
    case 'replacement_offline':return t('Keep KiteHop open on the new device and reconnect it to this computer.','请在新设备上保持 KiteHop 打开，并重新连接到这台电脑。')
    case 'previous_online':return t('The previous device is online. Disconnect it to continue.','原设备仍在线，请断开原设备后继续。')
    case 'membership':return t('Access has changed. Check the group members.','访问权限已变化，请检查设备组成员。')
    case 'chat_unavailable':return t('This device group is unavailable. Check it on this computer.','此设备组不可用，请在这台电脑上查看。')
    case 'storage':return describe(Error('storage'),t)
    default:return code?t('Check both devices and refresh the recovery status.','请检查两台设备并刷新恢复状态。'):undefined
  }
}

function loadError(err:unknown,t:Translate){
  if(err instanceof Error){
    if(['expired','not_found','device','input'].includes(err.message))return t('Devices or groups changed. Review the current list.','设备或分组信息有变，请重新核对列表。')
    if(err.message==='busy')return t('KiteHop is busy. Try again shortly.','KiteHop 正忙，请稍后重试。')
  }
  return describe(err,t)
}

function shortID(id:string,items:{id:string}[]){
  const short=id.slice(0,12)
  return items.some(item=>item.id!==id&&item.id.startsWith(short))?id:short
}

function deviceLabel(status:Status,id:string,t:Translate){
  const name=status.devices.find(d=>d.id===id)?.name||t('Device','设备')
  return <span className="restore-id"><bdi>{name}</bdi> <code title={id}>{shortID(id,status.devices)}</code></span>
}

function chatLabel(c:{id:string,name?:string},chats:{id:string,name?:string}[],t:Translate){
  const name=c.name?.trim()
  const showID=!name||chats.some(other=>other.id!==c.id&&other.name?.trim()===name)
  return <bdi>{name||t('Device group','设备组')} {showID&&<code title={c.id}>{shortID(c.id,chats)}</code>}</bdi>
}

export function RestoreLinks({base,status,open}:{base:Chat,status:Status,open:(id:string)=>void}){
  const t=useT()
  const [items,setItems]=useState<RestoreRequest[]>([])
  const [error,fail]=useState<unknown>()
  const [revision,reload]=useState(0)
  useEffect(()=>{
    const ctl=new AbortController()
    let timer:number|undefined
    async function read(){
      try{
        const rows=await listRestores(base,ctl.signal)
        if(ctl.signal.aborted)return
        setItems(rows);fail(undefined)
        if(rows.some(r=>r.state==='waiting'||r.state==='attention'))timer=window.setTimeout(read,5000)
      }catch(err){if(!ctl.signal.aborted)fail(err)}
    }
    void read()
    return ()=>{ctl.abort();clearTimeout(timer)}
  },[base.id,base.device,revision,status])
  if(error)return <button className="restore-link" title={loadError(error,t)} onClick={()=>reload(v=>v+1)}>
    <Icon name="relay"/><span className="summary">{t('Retry loading restores','重新加载恢复请求')}</span>
  </button>
  return items.map(r=><button key={r.replacement} className="restore-link" aria-haspopup="dialog"
    title={stateLabel(r.state,t)+' · '+shortID(r.replacement,status.devices)} onClick={()=>open(r.replacement)}>
    <Icon name="relay"/><span className="summary">{stateLabel(r.state,t)}{deviceLabel(status,r.replacement,t)}</span>
  </button>)
}

type Snapshot={request?:RestoreRequest,status:Status}
type Action={busy:boolean,commit:(choice?:RestoreChoice)=>void}
export function RestoreDialog({base,replacement,close}:{base:Chat,replacement:string,close:()=>void}){
  const t=useT()
  const [snapshot,show]=useState<Snapshot>()
  const [error,fail]=useState<unknown>()
  const [failure,warn]=useState<{state:RestoreRequest['state'],err:unknown}>()
  const [revision,reload]=useState(0)
  const [busy,working]=useState(false)
  const [stopTarget,confirmStop]=useState<string>()
  const stopButton=useRef<HTMLButtonElement>(null)
  const cancelButton=useRef<HTMLButtonElement>(null)
  const posting=useRef(false)
  const life=useLifetime()
  const request=snapshot?.request
  const activePlan=!error&&(request?.state==='waiting'||request?.state==='attention')?request.previous:undefined
  const stopping=!!stopTarget&&stopTarget===activePlan
  function cancelStop(){
    confirmStop(undefined)
    requestAnimationFrame(()=>stopButton.current?.focus())
  }
  useEffect(()=>{
    if(stopping)cancelButton.current?.focus()
    else if(stopTarget)confirmStop(undefined)
  },[stopping,stopTarget])
  const actionError=failure?.state===request?.state?failure?.err:undefined
  useEffect(()=>{
    if(busy)return
    const ctl=new AbortController()
    const {signal}=ctl
    let timer:number|undefined
    async function read(){
      try{
        const [rows,status]=await Promise.all([listRestores(base,signal),client(base.id).get<Status>('status',signal)])
        if(signal.aborted||posting.current)return
        if(status.id!==base.device||status.removed)throw Error('rejoin_state')
        const request=rows.find(r=>r.replacement===replacement)
        show({request,status});fail(undefined)
        if(request&&request.state!=='complete')timer=window.setTimeout(read,4000)
      }catch(err){if(!signal.aborted&&!posting.current)fail(err)}
    }
    void read()
    return ()=>{ctl.abort();clearTimeout(timer)}
  },[base.id,base.device,replacement,revision,busy])
  async function commit(choice?:RestoreChoice){
    const signal=life.current
    if(!signal||signal.aborted||!request||!snapshot||posting.current||error)return
    posting.current=true
    working(true);warn(undefined)
    try{
      await submitRestore(base,snapshot.status,request,choice,signal)
      if(signal.aborted)return
      if(!choice||'stop' in choice){close();return}
    }catch(err){if(!signal.aborted)warn({state:request.state,err})}
    // An interrupted response can still mean success. Read the saved state
    // before enabling another action, never replay a write automatically.
    if(!signal.aborted){
      show(undefined)
      posting.current=false
      working(false)
      reload(v=>v+1)
    }
  }
  const title=stopping?t('Stop recovery?','停止恢复？'):request?.state==='choose'?t('Restore a device','恢复设备身份'):t('Device recovery','设备恢复')
  return <Modal title={title} busy={busy} close={stopping?cancelStop:close}>
    <div className="restore-panel">
      {error?<p role="alert">{loadError(error,t)}</p>
        :!snapshot?<p role="status">{t('Checking devices…','正在核对设备…')}</p>
        :!request?<p role="status">{t('This request is no longer pending. Check Devices for the latest status.','该请求已不在待处理列表，请到“设备”查看最新状态。')}</p>
        :<>
          <div className="restore-new"><Icon name="devices"/>{t('New device','新设备')}{deviceLabel(snapshot.status,replacement,t)}</div>
          {request.state==='choose'?
            <Chooser request={request} actionError={actionError} status={snapshot.status} busy={busy} commit={commit}/>:
            <>
              {!stopping&&<h3 role="status">{stateLabel(request.state,t)}</h3>}
              {request.previous&&<div className="restore-old">{t('Previous device','原设备')}{deviceLabel(snapshot.status,request.previous,t)}</div>}
              {stopping?<p className="warning">{t('Only the remaining steps will stop. Restored device groups and access already granted will stay in place. Removed members won’t be added back.',
                '只停止后续步骤。已恢复的设备组和已授予的权限会保留，已移除的成员不会加回。')}</p>:<>
              {request.reason&&<p>{reason(request.reason,t)}</p>}
              {request.chats?.map((c,_,rooms)=><div className="restore-state" key={c.id}>
                {chatLabel(c,rooms,t)}<span>{stateLabel(c.state,t)}</span>
                {c.reason&&<small>{reason(c.reason,t)}</small>}
              </div>)}
              {request.state!=='complete'&&<p>{t('You can close this window and check progress in Devices.','可关闭此窗口，稍后在“设备”查看进度。')}</p>}
              {!!actionError&&<p role="alert">{loadError(actionError,t)}</p>}
              </>}
            </>}
        </>}
      {stopping?<footer key="stop">
        <button className="button" ref={cancelButton} disabled={busy} onClick={cancelStop}>{t('Cancel','取消')}</button>
        <button className="button destructive" disabled={busy} onClick={()=>commit({previous:stopTarget,stop:true})}>{t('Confirm stop','确认停止')}</button>
      </footer>:(!!error||snapshot&&request?.state!=='choose')&&<footer key="progress">
        {activePlan&&<button className="button danger" ref={stopButton} disabled={busy} onClick={()=>confirmStop(activePlan)}>{t('Stop recovery','停止恢复')}</button>}
        <button className="button" disabled={busy} onClick={()=>close()}>{t('Close','关闭')}</button>
        {request?.state==='complete'&&!error?
          <button className="button primary" disabled={busy} onClick={()=>commit()}>{t('Dismiss','收起')}</button>:
          <button className="button primary" disabled={busy} onClick={()=>reload(v=>v+1)}>{error?t('Retry','重试'):t('Refresh','刷新')}</button>}
      </footer>}
    </div>
  </Modal>
}

function Chooser({request,status,busy,commit,actionError}:Action&{request:RestoreRequest,status:Status,actionError:unknown}){
  const t=useT()
  const [previous,select]=useState('')
  const [selected,check]=useState<string[]>([])
  const [changed,review]=useState<'pending'|'reviewed'>()
  useLayoutEffect(()=>{
    const revised=reviseRestore(status,request,previous,selected)
    if(revised){
      select(revised.previous)
      check(revised.chats)
      review('pending')
    }
  },[status,request,previous,selected])
  const options=request.options??[]
  const choice=options.find(o=>o.device===previous)
  const live=(id:string)=>status.devices.find(d=>d.id===id&&d.current&&!d.removed)
  const online=live(request.replacement)?.online===true
  const canSelect=(id:string)=>live(id)?.online===false&&online&&canPair(status)
  const hint=reason(request.reason,t)||(!canPair(status)?loadError(Error('busy'),t):!online?reason('replacement_offline',t):
    !options.length?t('There are no eligible offline devices. Disconnect the previous device to make it available.','没有可替换的离线设备。若原设备在线，请先断开连接。'):undefined)
  return <>
    <fieldset disabled={busy}>
      <legend>{t('Which device did you reinstall KiteHop on?','你在哪台设备上重装了 KiteHop？')}</legend>
      {hint&&<p role="status">{hint}</p>}
      {options.map(o=><label key={o.device}>
        <input type="radio" name="previous" checked={previous===o.device} disabled={!canSelect(o.device)}
          onChange={()=>{select(o.device);check([]);review(undefined)}}/>
        {deviceLabel(status,o.device,t)}
        {live(o.device)?.online!==false&&<small>{live(o.device)?.online?t('Online · disconnect first','在线，请先断开'):t('Unavailable','已不可用')}</small>}
      </label>)}
    </fieldset>
    {choice&&<>
      <fieldset disabled={busy||!canSelect(previous)}>
        <legend>{t('Shared device groups to restore','选择要恢复的共同设备组')}</legend>
        <p>{t('Only selected groups will share their available history. All other groups keep their members and sharing settings.',
          '勾选的设备组会同步已有的可用历史。未勾选的设备组保留原成员，本次不会向新设备共享。')}</p>
        {choice.chats?.length?choice.chats.map((c,_,rooms)=><label key={c.id}>
          <input type="checkbox" checked={selected.includes(c.id)} onChange={e=>{
            const checked=e.target.checked
            check(ids=>checked?[...new Set([...ids,c.id])]:ids.filter(id=>id!==c.id))
          }}/>
          {chatLabel(c,rooms,t)}
        </label>):<p>{t('No eligible shared device groups.','没有可恢复的共同设备组。')}</p>}
      </fieldset>
      <p className="warning">{t('The old identity will lose access to All devices and the selected groups. Earlier messages keep their original authors.',
        '旧身份在“所有设备”和勾选的设备组中失效。历史消息保留原作者。')}</p>
    </>}
    <p>{t('All devices uses the history setting you chose when pairing.','“所有设备”沿用本次配对时的历史选择。')}</p>
    {!!actionError&&<p role="alert">{loadError(actionError,t)}</p>}
    {changed&&<>
      <p role="alert">{t('A selected device or group is no longer available. Check your choices again.','部分设备或设备组已不可用，请重新核对选择。')}</p>
      <button className="button" disabled={busy||changed==='reviewed'} onClick={()=>review('reviewed')}>{t('Reviewed','已核对')}</button>
    </>}
    <footer>
      <button className="button" disabled={busy||changed==='pending'} onClick={()=>commit()}>{t('Keep as new device','保留为新设备')}</button>
      <button className="button primary" disabled={busy||changed==='pending'||!choice||!canSelect(previous)} onClick={()=>commit({previous,chats:selected})}>{t('Confirm replacement','确认替换')}</button>
    </footer>
  </>
}
