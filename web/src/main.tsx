import {useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore} from 'react'
import {createRoot} from 'react-dom/client'
import {canInvite,canPair,client,login, content, type Status, type Message, type Device, type Preferences} from './api'
import {Language, useT, describe} from './language'
import {directory,DeviceSidebar,DeviceDetails} from './devices'
import {VerificationBoundary} from './VerifyComputer'
import {ChatWindow,Sidebar,chatName,useChats} from './chats'
import {Manage,type Panel} from './manage'
import {SearchBox,SearchAll} from './search'
import type {Search} from './formats'
import {useAPI,useLive, useLifetime} from './live'
import {Modal, Pair, type Mode, type PairResult} from './dialog'
import {RestoreDialog,RestoreLinks} from './restore'
import {CaptureShortcuts} from './Screen'
import {Composer, History} from './messages'
import {StorageNotice} from './files'
import {Icon, Logo, Illustration} from './art'
import {Settings} from './preferences'
import {usePages, usePanelFocus, TabBar, Viewer} from './viewer'
import {useWebPanel,WebViewer} from './WebViewer'
import {caption, installWindowDrag} from './windowDrag'
import './style.css'
import './workspace.css'
import './chats.css'
import './devices.css'

// The navigation rail and two usable panes fit once the chat list folds away.
const wideScreen=matchMedia('(min-width: 720px)')
function watchWidth(change:()=>void) {
  wideScreen.addEventListener('change',change)
  return ()=>wideScreen.removeEventListener('change',change)
}

type Confirm = {kind:'remove', device:Device,scope?:string,chat:string} | {kind:'delete', message:Message}
type Pairing = {mode:Mode, status:Status,scope?:string,after?:string}

function ConfirmDialog({choice, close, done}: {choice:Confirm,close:()=>void,done:()=>void}) {
  const t = useT()
  const [error,setError] = useState<unknown>()
  const [working,setWorking] = useState(false)
  const current=useAPI()
  const {remove}=choice.kind==='remove'&&choice.scope?client(choice.scope):current
  const life = useLifetime()
  const device = choice.kind==='remove'
  async function commit() {
    const signal = life.current
    if (!signal || signal.aborted || working) return
    setWorking(true)
    try {
      await remove(device ? 'devices/'+choice.device.id : 'messages/'+choice.message.id,signal)
      if (!signal.aborted) done()
    } catch (err) {if (!signal.aborted) {setError(err);setWorking(false)}}
  }
  return <Modal title={device?t('Remove device?','移除设备？'):t('Delete message?','删除消息？')} close={close}>
    <blockquote dir="auto">{device ? choice.device.name + ' · ' + choice.device.id.slice(0,12) : content(choice.message,t('Attachment','附件')).slice(0,200)}</blockquote>
    <p>{device ? t('This device will stop syncing “'+choice.chat+'”. Copies it already has will remain there.', '此设备会停止同步“'+choice.chat+'”，已收到的内容仍会保留。') :
      choice.message.file ? t('This permanently deletes the message and its attachment from KiteHop on all your devices when they sync. Files saved separately are kept.', '同步后将从所有设备的 KiteHop 中永久删除这条消息和附件。另存的文件会保留。') :
      t('This will delete the message on all your devices when they sync. This cannot be undone.', '所有设备同步时都会删除这条消息。此操作无法撤销。')}</p>
    {!!error && <p role="alert">{describe(error,t)}</p>}
    <footer><button className="button" onClick={close}>{t('Cancel','取消')}</button>
      <button className="button destructive" onClick={commit} disabled={working}>{device?t('Remove device','移除设备'):t('Delete','删除')}</button></footer>
  </Modal>
}

function App({systemZh,setLanguage}:{systemZh:boolean,setLanguage:(value:Preferences['language'])=>void}) {
  const t = useT()
  const chats=useChats()
  const [revision,refresh] = useState(0)
  // Dissolved groups keep their local message feed. Only the previous
  // identity's history is read from the separate /archives endpoint.
  const [previous,setPrevious]=useState(false)
  const saved=!!chats.current?.hidden
  const archive=previous&&!saved
  const inArchive=archive||saved
  useLayoutEffect(()=>{if(saved)setPrevious(false)},[saved])
  const dissolved=!!chats.current?.dissolved
  const {status:s,items,error,files,stalled} = useLive(archive,revision,chats.refresh)
  const [drawer,setDrawer] = useState(false)
  const [query,setQuery] = useState<Search>()
  const [searchAll,findAll]=useState(false)
  const [panel,show]=useState<Panel>()
  const [pair,setPair] = useState<Pairing>()
  const [restore,setRestore]=useState<{chat:string,owner:string,replacement:string,error?:string}>()
  const [restoreRevision,refreshRestores]=useState(0)
  const [confirm,setConfirm] = useState<(Confirm & {owner:string})>()
  const [setting,setSetting] = useState(false)
  const [selectedDevice,selectDevice]=useState<string>()
  const devices=selectedDevice!==undefined
  const canBrowse=!!(s?.attachments && s.grouped && !s.removed)
  const library=canBrowse&&query?.kind==='files'&&!archive
  const preview=canBrowse && !!s?.previews && !archive && !error
  const [toast,setToast] = useState('')
  const tabs=usePages(files,items,preview,error?'':s?.id||'',archive,setToast)
  const web=!setting&&!devices&&tabs.active&&'url' in tabs.active?tabs.active:undefined
  const webPanel=useWebPanel(tabs.pages,web,tabs.close)
  const wide=useSyncExternalStore(watchWidth,()=>wideScreen.matches)
  const [expanded,setExpanded]=useState(false)
  useEffect(()=>{
    if(!drawer)return
    const collapse=()=>setDrawer(false)
    window.addEventListener('resize',collapse)
    return ()=>window.removeEventListener('resize',collapse)
  },[drawer])
  const base=chats.entries.find(c=>c.primary)
  const restoring=base&&restore?.owner===base.device&&restore.chat===base.id?restore:undefined
  useEffect(()=>{if(restore&&!restoring)setRestore(undefined)},[restore,restoring])
  const [snapshot,update]=useState<Status>()
  const [baseError,fail]=useState<unknown>()
  const needsPrimary=!!base&&!chats.current?.primary&&!!(devices||panel||pair?.scope||confirm?.kind==='remove'&&confirm.scope)
  const primary=needsPrimary?(base?.device===snapshot?.id?snapshot:undefined):s
  const book=directory(devices?primary:undefined,selectedDevice)
  // A secondary chat's stream only reports its own peers. Watch the main
  // device list while that view is open, without replacing the active chat.
  const primaryId=base?.id,primaryDevice=base?.device
  const trigger=devices?undefined:s
  useEffect(()=>{
    if(!needsPrimary || !primaryId){update(undefined);fail(undefined);return}
    const ctl=new AbortController()
    fail(undefined)
    const api=client(primaryId)
    async function read(){
      const value=await api.get<Status>('status',ctl.signal)
      if(ctl.signal.aborted)return
      if(value.id!==primaryDevice){chats.refresh();throw Error('rejoin_state')}
      update(value);fail(undefined)
    }
    async function watch(){
      if(!devices)return read()
      for await(const event of api.stream('events',ctl.signal)){
        if(ctl.signal.aborted)return
        if(event.type==='refresh'||event.type==='chats'||event.type==='ready')chats.refresh()
        if(['ready','refresh','devices','chats'].includes(event.type))await read()
      }
    }
    void watch().catch(err=>{
      if(!ctl.signal.aborted){update(undefined);fail(err);chats.refresh()}
    })
    return ()=>ctl.abort()
  },[primaryId,primaryDevice,devices,needsPrimary,revision,chats.refresh,trigger])
  const confirmOwner=confirm?.kind==='remove'&&confirm.scope?primary:s
  const validConfirm=confirm&&confirm.owner===confirmOwner?.id&&!confirmOwner.removed?confirm:undefined
  const pairOwner=pair?.scope?primary:s
  const split=wide && !!tabs.active && !setting && !devices && !expanded
  const covered=setting || devices || (!!tabs.active && !split)
  const currentMessage=tabs.active && items?.find(m=>m.id===tabs.active!.id)
  const author=currentMessage?.author
  const source=author && s?.devices.find(d=>d.id===author)?.name
  useEffect(()=>{if(!tabs.active||!wide)setExpanded(false)},[tabs.active,wide])
  usePanelFocus(setting?'settings':devices?(drawer?'device-list':'devices'):tabs.active?.id||'',tabs.pages.length,split)
  const select=(id:string)=>{setSetting(false);tabs.select(id);setDrawer(false)}
  useEffect(()=>{
    if (s) setLanguage(s.preferences?.language ?? 'system')
    if (!s) {setSetting(false);selectDevice(undefined)}
  },[s,setLanguage])
  useEffect(()=>{
    if (!toast) return
    const timer = window.setTimeout(()=>setToast(''),2500)
    return ()=>clearTimeout(timer)
  },[toast])
  const focusSearch=useRef(false)
  useLayoutEffect(()=>{
    if(focusSearch.current&&!drawer){
      focusSearch.current=false
      document.querySelector<HTMLInputElement>('.conversation .search input')?.focus()
    }
  },[drawer,query])
  useEffect(()=>{
    function escape(e:KeyboardEvent) {
      if (e.isComposing||e.keyCode===229||e.defaultPrevented||pair||validConfirm||document.querySelector('dialog[open]'))return
      if ((e.metaKey||e.ctrlKey) && !e.altKey){
        const key=e.key.toLowerCase()
        if(key==='k' && chats.current){
          e.preventDefault()
          setDrawer(false)
          findAll(true)
        }
        if(key==='f'&&devices&&!setting){
          e.preventDefault()
          if(matchMedia('(max-width:760px)').matches)setDrawer(true)
          requestAnimationFrame(()=>document.querySelector<HTMLInputElement>('.device-sidebar input')?.focus())
        }
        if(key==='f' && !covered && (s?.grouped || archive)){
          e.preventDefault()
          focusSearch.current=true
          setDrawer(false)
          setQuery(old=>old?{...old}:{text:''})
        }
      }
      if ((e.metaKey||e.ctrlKey) && e.key.toLowerCase()==='w'&&tabs.active&&!setting&&!devices){
        e.preventDefault()
        tabs.close(tabs.active.id)
      }
      if(e.key==='Escape'){
        if (drawer) setDrawer(false)
        else if(setting) setSetting(false)
        else if(devices) selectDevice(undefined)
        else if(e.target instanceof HTMLInputElement && e.target.type==='search') {
          e.preventDefault()
          setQuery(undefined)
          document.querySelector<HTMLButtonElement>('.top .search-toggle')?.focus()
        }
        else if(wide&&expanded) setExpanded(false)
        else if(tabs.active) tabs.select('')
        else setQuery(undefined)
      }
    }
    document.addEventListener('keydown',escape)
    return ()=>document.removeEventListener('keydown',escape)
  },[drawer,pair,validConfirm,setting,devices,tabs,expanded,wide,chats.current,s?.grouped,archive,covered])

  // The catalog can be ready before the first status response. Preserve
  // commands issued during startup but retire them with a previous identity.
  const identity=useRef<string>(undefined)
  useLayoutEffect(()=>{
    if(identity.current && identity.current!==s?.id){
      setConfirm(undefined);setQuery(undefined);show(undefined);findAll(false)
    }
    if(s)identity.current=s.id
  },[s?.id])

  useEffect(()=>{
    if(confirm&&!validConfirm)setConfirm(undefined)
  },[confirm,validConfirm])

  function open(mode: Mode) {
    if (s && (mode!=='add'||canPair(s))) setPair({mode,status:s})
    setDrawer(false)
  }
  function pairDevice(after?:string) {
    if(!primary || !canPair(primary))return
    show(undefined)
    setDrawer(false)
    setPair({mode:'add',status:primary,scope:base?.id,after})
  }
  function leaveDevices(){
    selectDevice(undefined)
    setSetting(false)
    setDrawer(false)
  }
  function forget(device:Device,all:boolean){
    if(!s||!primary)return
    show(undefined)
    setConfirm({owner:all?primary.id:s.id,kind:'remove',device,scope:all?base?.id:undefined,
      chat:all?t('All devices','所有设备'):name})
  }
  function navigate(history:boolean) {
    selectDevice(undefined)
    select('')
    setPrevious(history&&!saved)
    setDrawer(false)
    setQuery(undefined)
  }
  function finish(result:PairResult) {
    setPair(undefined)
    if(!devices)navigate(false)
    refresh(v=>v+1)
    if (result.kind === 'abandoned') {
      setToast(t('Pairing abandoned. Check the other device for an unused entry.','已放弃配对，请检查另一台设备上是否有多余的记录。'))
    } else {
      if(result.restore&&base&&pair?.status.id===base.device&&(!pair.scope||pair.scope===base.id)){
        setRestore({chat:base.id,owner:base.device,...result.restore})
        return
      }
      if(pair?.after)show({kind:'invite',chat:pair.after})
      const name = result.name?.trim()
      setToast(name ? t('Connected to '+name,'已和'+name+'连接') : t('Connected','已连接'))
    }
  }
  const name=chats.current?chatName(chats.current,t,chats.entries):t('All devices','所有设备')
  const custom=!!chats.current&&!chats.current.primary
  const others = s?.devices.filter(d=>d.id!==s.id && d.current) || []
  const connected = others.filter(d=>d.online).length
  const pending = s?.pending || s?.rejoin_pending
  const ready = s?.grouped && !archive
  const canAdd = ready && canPair(s) &&
    (!custom || chats.current?.device===s.id && canInvite(chats.current))
  const addLabel = t('Add a device','添加设备')
  const joinLabel = t('Join from this computer','从这台电脑加入')
  const archiveLabel = t('Local archive','本机存档')
  const detailsLabel = dissolved?t('Device group details','设备组详情'):t('Device group members','设备组成员')
  const activity = archive ? t('Read-only · Only on this computer','只读 · 仅本机可见')
    : dissolved ? t('Dissolved · Read-only on this computer','已解散 · 本机只读')
    : !s ? t('Connecting…','连接中…')
    : s.removed ? t('Removed','已移除')
    : connected ? <><i className="online"/>{t(
      connected === 1 ? 'Connected to 1 device' : `Connected to ${connected} devices`,
      `已连接 ${connected} 台设备`
    )}</>
    : others.length ? t('Other devices offline','其他设备离线')
    : t('This computer only','仅本机')
  const joining=chats.current&&!chats.current.primary&&!s?.grouped
  const actionLabel = pending?t('Resume pairing','继续配对'):s?.removed?t('Re-pair this computer','重新配对这台电脑'):addLabel
  return <div className={'app'+(chats.current?' has-chats':'')+(drawer?' drawer-open':'')}>
    <CaptureShortcuts active={!!s&&!error}/>
    {drawer && <button className="scrim" aria-label={t('Close menu','收起菜单')} onClick={()=>setDrawer(false)}/>}
    <aside>
      <div className="brand" aria-label="KiteHop"><Logo/></div>
      <nav>
        <button title={t('Messages','消息')} className={!inArchive&&!covered?'selected':''} onClick={()=>{
          navigate(false)
          // Enter All devices only on an explicit return to Messages.
          // Moving a chat between lists never installs a new recipient.
          if(saved)chats.switchTo('')
          else if(!drawer&&!archive&&!covered&&!tabs.active&&chats.current&&matchMedia('(max-width:760px)').matches)setDrawer(true)
        }}><Icon name="message" size={22}/></button>
        <button className={'devices-link'+(devices&&!setting?' selected':'')} title={t('Devices','设备')} disabled={!s} onClick={()=>{
          if(!base){show({kind:'devices'});return}
          setSetting(false)
          selectDevice(selectedDevice??'')
          setDrawer(matchMedia('(max-width:760px)').matches&&(!devices||setting||!drawer))
        }}><Icon name="devices" size={21}/></button>
        {s && typeof s.removed==='boolean' && <button title={archiveLabel} className={inArchive&&!covered?'selected':''} onClick={()=>{
          navigate(true)
          setDrawer(matchMedia('(max-width:760px)').matches&&chats.entries.some(c=>c.hidden)&&(!inArchive||covered||!drawer))
        }}><Icon name="archive" size={21}/></button>}
      </nav>
      <button disabled={!s} title={t('Settings','设置')} className={'settings-link'+(setting?' selected':'')} onClick={()=>{setSetting(true);setDrawer(false)}}><Icon name="gear" size={21}/></button>
    </aside>
    {devices?<DeviceSidebar book={book} status={primary} pair={()=>pairDevice()} drawer={drawer}
      restores={base&&primary?.id===base.device&&!primary.removed&&<RestoreLinks key={base.id+base.device+restoreRevision}
        base={base} status={primary} open={replacement=>setRestore({chat:base.id,owner:base.device,replacement})}/>}
      error={needsPrimary?baseError:error} retry={()=>refresh(v=>v+1)}
      choose={id=>{selectDevice(id);setSetting(false);setDrawer(false)}}/>:chats.current&&<Sidebar archive={inArchive} choose={chat=>{navigate(false);chats.switchTo(chat.id)}}
      menu={()=>{setDrawer(false);show({kind:'menu'})}} search={()=>{setDrawer(false);findAll(true)}}
      status={s} live={!archive&&!!items} last={items?.at(-1)}/>}
    {searchAll&&<SearchAll close={()=>findAll(false)} show={(chat,id)=>{
      findAll(false)
      navigate(false)
      chats.locate(chat,id)
    }}/>}
    {panel&&(s&&primary?<Manage key={panel.kind+primary.id} panel={panel} status={s} primary={primary} show={show}
      saved={setToast} pair={pairDevice} forget={forget}/>:<Modal title={t('Devices','设备')} close={()=>show(undefined)}>
        {baseError||error?<p role="alert">{describe(baseError||error,t)}</p>:<p>{t('Loading…','加载中…')}</p>}
      </Modal>)}
    <main className={split?'split':''} inert={drawer}>
      <div className="work-area" inert={covered}>
      <div className="conversation">
      <header className="top">
        {chats.current&&<button className="mobile icon" title={t('Device groups','设备组')} onClick={()=>setDrawer(true)}><Icon name="panel"/></button>}
        <div className="title">
          <h1 className="current-chat">
            <button className="switch-chat" disabled={!s||archive||chats.current?.incoming} title={detailsLabel} onClick={()=>show({kind:custom?'members':'devices'})}>
              <bdi>{name}</bdi><Icon name="caret" size={15}/>
            </button>
            {(archive||chats.current?.hidden)&&<span>{archiveLabel}</span>}
          </h1>
          <button className="connection" disabled={!s||archive||chats.current?.incoming} title={detailsLabel} onClick={()=>show({kind:custom?'members':'devices'})}>{activity}</button>
        </div>
        <div className="conversation-tools">
          {(ready || archive) && <button className="icon search-toggle" title={t('Search messages','搜索消息')} aria-pressed={!!query} onClick={()=>setQuery(query?undefined:{text:''})}><Icon name="search" size={20}/></button>}
          {canAdd && <button className="icon" title={custom?t('Invite devices','邀请设备'):addLabel} onClick={()=>custom?show({kind:'invite',chat:chats.current!.id}):open('add')}><Icon name="plus" size={21}/></button>}
        </div>
      </header>
      {query&&<SearchBox value={query} change={setQuery} close={()=>setQuery(undefined)}/>}
      {error ? <div className="center" role="alert"><Logo/><h2>{t('Connection interrupted','连接中断')}</h2><p>{describe(error,t)}</p><button className="button" onClick={()=>refresh(v=>v+1)}>{t('Retry','重试')}</button></div> :
      !s || !items ? <div className="center">
        <div role="status">{stalled?t('Message history is taking longer than usual.','消息记录加载较慢。'):t('Loading…','加载中…')}</div>
        {stalled&&<button className="button" onClick={()=>refresh(v=>v+1)}>{t('Retry','重试')}</button>}
      </div> :
      !s.grouped && !archive && chats.current?.incoming ? <div className="center" role="status">{t('Joining the device group…','正在加入设备组…')}</div> :
      !s.grouped && !archive ? <>
        <section className="center intro">
          <Illustration/>
          <h2>{pending?t('Finish pairing','完成配对'):t('Connect your devices','连接你的设备')}</h2>
          <p>{pending?t('Keep the other device online to check the result of your last attempt.', '请让另一台设备保持在线，以查询上次的配对结果。') :
            t('Send text, photos and files between your own devices. Only pair devices you own. Open KiteHop on both devices on the same network.', '在你自己的设备之间传文字、图片和文件。请只配对自己的设备。将两台设备连到同一网络，分别打开 KiteHop。')}</p>
          {pending||joining?<button className="button primary" onClick={()=>open('join')}><Icon name="link"/>{pending?actionLabel:joinLabel}</button>:
            <div className="pair-choices">
              <button type="button" onClick={()=>open('add')}>
                <i><Icon name="plus" size={21}/></i>
                <span>{addLabel}<small>{t('Start here if this is your first pair.','首次配对，从这里开始。')}</small></span>
                <Icon name="next" size={16}/>
              </button>
              <button type="button" onClick={()=>open('join')}>
                <i><Icon name="link" size={20}/></i>
                <span>{joinLabel}<small>{t('The other device has already started pairing.','另一台设备已点「开始配对」。')}</small></span>
                <Icon name="next" size={16}/>
              </button>
            </div>}
        </section>
        <div className="security"><Icon name="lock" size={15}/>{t('End-to-end encrypted','端到端加密')}</div>
      </> :
      <History addDevice={canAdd&&!custom&&!others.length?()=>open('add'):undefined} openLink={tabs.openLink} active={tabs.active?.id} key={s.id+archive+s.removed+library} covered={covered} preview={preview?tabs.open:undefined} library={library} status={s} items={items} files={files} archive={archive} query={query} focus={!query&&!archive&&chats.destination?.device===s.id?chats.destination:undefined} remove={dissolved?undefined:message=>setConfirm({owner:s.id,kind:'delete',message})} notify={setToast}/>}
      {ready && !dissolved && s.removed && <div className="recovery"><p>{t('This computer was removed. Add it again from a trusted device.', '这台电脑已被移除，请通过仍有权限的可信设备重新配对。')}</p>
        <button className="button primary" onClick={()=>open('rejoin')}>{actionLabel}</button></div>}
      {!dissolved&&<StorageNotice report={files}/>}
      {s?.grouped && !dissolved && !s.removed && <Composer key={s.id} status={s} suspended={covered} hidden={archive || library || !!error} sent={()=>setQuery(undefined)}/>}
      </div>
      </div>
      {!setting&&devices&&<DeviceDetails book={book} status={primary} error={needsPrimary?baseError:error}
        retry={()=>refresh(v=>v+1)} showList={()=>setDrawer(true)} back={leaveDevices}
        open={id=>{navigate(false);chats.switchTo(id)}}
        rename={id=>show({kind:'devices',edit:id})} forget={d=>forget(d,true)}/>}
      {!setting&&!devices&&!!tabs.pages.length&&<div className={'preview-pane'+(tabs.active?' reading':'')}>
        <div className="tab-row">
          <TabBar tabs={tabs} webStates={webPanel.states} home={library?t('Files','文件'):t('Messages','消息')} select={select} split={split}/>
          {wide&&tabs.active&&<button className="icon" title={expanded?t('Show messages','显示消息'):t('Expand preview','展开预览')} onClick={()=>setExpanded(!expanded)}><Icon name={expanded?'panel':'fit'}/></button>}
        </div>
        {web&&<WebViewer key={web.id} page={web} panel={webPanel} notify={setToast}/>}
        {tabs.active&&!('url' in tabs.active)&&currentMessage&&<Viewer key={tabs.active.id} file={tabs.active} source={source} notify={setToast}
          remove={dissolved?undefined:()=>setConfirm({owner:tabs.active!.device,kind:'delete',message:currentMessage})}/>}
      </div>}
      <Settings open={setting} status={s} systemZh={systemZh} back={()=>setSetting(false)}/>
      {toast && <div className="toast" role="status">{toast}</div>}
    </main>
    {pair && <Pair {...pair} active={pair.status.id===pairOwner?.id&&(pair.mode!=='add'||canPair(pairOwner))} close={()=>{setPair(undefined);refresh(v=>v+1)}} complete={finish}/>}
    {restoring&&base&&(restoring.error?<Modal title={t('Device paired','配对成功')} close={()=>setRestore(undefined)}>
      <p role="alert">{t('The device was paired, but KiteHop couldn’t save the recovery request. The previous identity is unchanged.',
        '设备已配对，但未能保存恢复请求，原身份未变更。')}</p>
      {restoring.error==='storage'&&<p>{describe(Error('storage'),t)}</p>}
      <footer><button className="button primary" onClick={()=>setRestore(undefined)}>{t('Done','完成')}</button></footer>
    </Modal>:<RestoreDialog key={base.id+base.device+restoring.replacement} base={base} replacement={restoring.replacement} close={()=>{
      setRestore(undefined);refreshRestores(v=>v+1);chats.refresh()
    }}/>)}
    {validConfirm && <ConfirmDialog choice={validConfirm} close={()=>setConfirm(undefined)} done={()=>{
      setToast(validConfirm.kind==='delete'?t('Message deleted','消息已删除'):t('Device removed','设备已移除'))
      setConfirm(undefined)
    }}/>}
  </div>
}

const launch = new AbortController()
const session = login(launch.signal).then(() => true, () => false)
// login applies the native platform class before its first await.
installWindowDrag(launch.signal)

function Caption() {
  const t=useT()
  return <div className="caption">
    <button title={t('Minimize','最小化')} onClick={()=>caption('minimize')}><svg viewBox="0 0 12 12"><path d="M1 6.5H11"/></svg></button>
    <button title={t('Maximize or restore','最大化或还原')} onClick={()=>caption('maximize')}><svg viewBox="0 0 12 12"><rect x="1.5" y="1.5" width="9" height="9"/></svg></button>
    <button title={t('Close window','关闭窗口')} onClick={()=>caption('close')}><svg viewBox="0 0 12 12"><path d="M1 1L11 11M11 1L1 11"/></svg></button>
  </div>
}

function Window() {
  const [language,setLanguage] = useState<Preferences['language']>('system')
  const [systemZh,setSystemZh] = useState(systemChinese)
  const zh = language === 'system' ? systemZh : language === 'zh'
  const [state,setState] = useState<'starting'|'ready'|'failed'>('starting')
  useEffect(()=>{
    const update = () => setSystemZh(systemChinese())
    window.addEventListener('languagechange',update)
    return ()=>window.removeEventListener('languagechange',update)
  },[])
  useEffect(()=>{document.documentElement.lang=zh?'zh-CN':'en'},[zh])
  useEffect(()=>{void session.then(ok=>setState(ok?'ready':'failed'))},[])
  return <Language.Provider value={zh}>
    {state==='ready'?<VerificationBoundary><ChatWindow><App systemZh={systemZh} setLanguage={setLanguage}/></ChatWindow></VerificationBoundary>:
      <div className="center boot"><Logo/>{state==='failed'?(zh?'请重新打开 KiteHop。':'Open KiteHop again.'): 'KiteHop'}</div>}
    {document.documentElement.classList.contains('windows')&&<Caption/>}
  </Language.Provider>
}

function systemChinese() {
  return navigator.language.toLowerCase().startsWith('zh')
}

const root = createRoot(document.getElementById('root')!)
root.render(<Window/>)
// Cancel browser navigation even before pairing or while disconnected.
// The composer can still opt in to a copy on the bubbling dragover event.
for (const event of ['dragover','drop'] as const) {
  window.addEventListener(event,e=>{
    if (!e.dataTransfer?.types.includes('Files')) return
    e.preventDefault()
    if (event==='dragover') e.dataTransfer.dropEffect = 'none'
  },true)
}
window.addEventListener('pagehide',()=>{launch.abort();root.unmount()},{once:true})
window.addEventListener('pageshow',e=>{if(e.persisted) location.reload()})
