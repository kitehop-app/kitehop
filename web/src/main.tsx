import {useEffect, useState, useSyncExternalStore} from 'react'
import {createRoot} from 'react-dom/client'
import {login, content, type Status, type Message, type Device, type Preferences} from './api'
import {Language, useT, describe} from './language'
import {Relay} from './relay'
import {ChatWindow,ChatSwitcher,useChats} from './chats'
import {useAPI,useLive, useLifetime} from './live'
import {Modal, Pair, type Mode, type PairResult} from './dialog'
import {Composer, History} from './messages'
import {StorageNotice} from './files'
import {Icon, Logo, Illustration} from './art'
import {Settings} from './preferences'
import {usePages, usePanelFocus, TabBar, Viewer} from './viewer'
import {caption, installWindowDrag} from './windowDrag'
import './style.css'
import './workspace.css'

const wideScreen=matchMedia('(min-width: 900px)')
function watchWidth(change:()=>void) {
  wideScreen.addEventListener('change',change)
  return ()=>wideScreen.removeEventListener('change',change)
}

type Confirm = {kind:'remove', device:Device} | {kind:'delete', message:Message}
type Pairing = {mode:Mode, status:Status}

function ConfirmDialog({choice, close, done}: {choice:Confirm,close:()=>void,done:()=>void}) {
  const t = useT()
  const [error,setError] = useState<unknown>()
  const [working,setWorking] = useState(false)
  const {remove}=useAPI()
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
    <p>{device ? t('This device will stop syncing. Copies it already has will remain there.', '此设备会停止同步。它已收到的内容仍会保留在该设备上。') :
      choice.message.file ? t('This permanently deletes the message and its attachment from KiteHop on all your devices when they sync. Files saved separately are kept.', '同步后将从所有设备的 KiteHop 中永久删除这条消息和附件。另存的文件会保留。') :
      t('This will delete the message on all your devices when they sync. This cannot be undone.', '所有设备同步时都会删除这条消息。此操作无法撤销。')}</p>
    {!!error && <p role="alert">{describe(error,t)}</p>}
    <footer><button className="button" onClick={close}>{t('Cancel','取消')}</button>
      <button className="button destructive" onClick={commit} disabled={working}>{device?t('Remove device','移除设备'):t('Delete','删除')}</button></footer>
  </Modal>
}

function App({systemZh,setLanguage}:{systemZh:boolean,setLanguage:(value:Preferences['language'])=>void}) {
  const t = useT()
  const [archive,setArchive] = useState(false)
  const [revision,refresh] = useState(0)
  const chats=useChats()
  const {status:s,items,error,files} = useLive(archive,revision,chats.refresh)
  const [drawer,setDrawer] = useState(false)
  const [query,setQuery] = useState<string>()
  const [pair,setPair] = useState<Pairing>()
  const [confirm,setConfirm] = useState<(Confirm & {owner:string})>()
  const [setting,setSetting] = useState(false)
  const [libraryDevice,setLibraryDevice] = useState<string>()
  const canBrowse=!!(s?.attachments && s.grouped && !s.removed)
  const library=canBrowse && libraryDevice===s?.id && !archive
  useEffect(()=>{if(!library)setLibraryDevice(undefined)},[library])
  const preview=canBrowse && !!s?.previews && !archive && !error
  const tabs=usePages(files,items,preview)
  const wide=useSyncExternalStore(watchWidth,()=>wideScreen.matches)
  const [expanded,setExpanded]=useState(false)
  const [devices,setDevices]=useState(false)
  const [relay,setRelay]=useState(false)
  const split=wide && !!tabs.active && !setting && !expanded
  const covered=setting || (!!tabs.active && !split)
  const currentMessage=tabs.active && items?.find(m=>m.id===tabs.active!.id)
  const author=currentMessage?.author
  const source=author && s?.devices.find(d=>d.id===author)?.name
  useEffect(()=>{if(!tabs.active||!wide)setExpanded(false)},[tabs.active,wide])
  usePanelFocus(setting?'settings':tabs.active?.id||'',tabs.pages.length,split)
  const select=(id:string)=>{setSetting(false);tabs.select(id);setDrawer(false)}
  const [toast,setToast] = useState('')
  useEffect(()=>{
    if (s) setLanguage(s.preferences?.language ?? 'system')
    if (!s) setSetting(false)
  },[s,setLanguage])
  useEffect(()=>{
    if (!toast) return
    const timer = window.setTimeout(()=>setToast(''),2500)
    return ()=>clearTimeout(timer)
  },[toast])
  useEffect(()=>{
    function escape(e:KeyboardEvent) {
      if (e.isComposing||e.keyCode===229||e.defaultPrevented||pair||confirm||document.querySelector('dialog[open]'))return
      if ((e.metaKey||e.ctrlKey) && e.key.toLowerCase()==='w'&&tabs.active&&!setting){
        e.preventDefault()
        tabs.close(tabs.active.id)
      }
      if(e.key==='Escape'){
        if (drawer) setDrawer(false)
        else if(setting) setSetting(false)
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
  },[drawer,pair,confirm,setting,tabs,expanded,wide])
  useEffect(()=>{setConfirm(undefined);setQuery(undefined);setDevices(false)},[s?.id])

  function open(mode: Mode) {
    if (s) setPair({mode,status:s})
    setDrawer(false)
  }
  function navigate(history:boolean,showFiles=false) {
    select('')
    setLibraryDevice(showFiles?s?.id:undefined)
    setArchive(history)
    setDrawer(false)
    setQuery(undefined)
  }
  function finish(result:PairResult) {
    setPair(undefined)
    navigate(false)
    refresh(v=>v+1)
    if (result.kind === 'abandoned') {
      setToast(t('Pairing abandoned. Check the other computer for an unused entry.','已放弃配对，请检查另一台电脑上是否有多余的记录。'))
    } else {
      const name = result.name?.trim()
      setToast(name ? t('Connected to '+name,'已和'+name+'连接') : t('Connected','已连接'))
    }
  }
  const local = s?.devices.find(d=>d.id===s.id) || (s && {id:s.id,name:s.name,current:true,online:true,removed:false})
  const others = s?.devices.filter(d=>d.id!==s.id && d.current) || []
  const connected = others.filter(d=>d.online).length
  const pending = s?.pending || s?.rejoin_pending
  const ready = s?.grouped && !archive
  const canAdd = ready && !s.removed
  const addLabel = t('Add a device','添加设备')
  const joinLabel = t('Join from this computer','从这台电脑加入')
  const archiveLabel = t('Local archive','本机存档')
  const relayLabel = t('Clipboard relay','剪贴板接力')
  const activity = archive ? t('Read-only · Only on this computer','只读 · 仅本机可见')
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
  return <div className={'app'+(drawer?' drawer-open':'')}>
    {drawer && <button className="scrim" aria-label={t('Close menu','收起菜单')} onClick={()=>setDrawer(false)}/>}
    <aside>
      <div className="brand" aria-label="KiteHop"><Logo/><button className="mobile icon" onClick={()=>setDrawer(false)} title={t('Close','关闭')}><Icon name="close"/></button></div>
      <nav>
        <button title={t('Messages','消息')} className={!archive&&!library&&!covered?'selected':''} onClick={()=>navigate(false)}><Icon name="inbox" size={21}/></button>
        {canBrowse && <button title={t('Files','文件')} className={library&&!covered?'selected':''} onClick={()=>navigate(false,true)}><Icon name="folder" size={21}/></button>}
        <button className="relay-link" title={relayLabel} aria-label={relayLabel} aria-haspopup="dialog" onClick={()=>{setDrawer(false);setRelay(true)}}><Icon name="relay" size={21}/></button>
        {s && typeof s.removed==='boolean' && <button title={archiveLabel} className={archive&&!covered?'selected':''} onClick={()=>navigate(true)}><Icon name="archive" size={21}/></button>}
      </nav>
      <button className="devices-link" title={t('Devices','设备')} disabled={!s} onClick={()=>{setDrawer(false);setDevices(true)}}><Icon name="devices" size={21}/></button>
      <button disabled={!s} title={t('Settings','设置')} className={'settings-link'+(setting?' selected':'')} onClick={()=>{setSetting(true);setDrawer(false)}}><Icon name="gear" size={21}/></button>
    </aside>
    {relay&&<Modal title={relayLabel} close={()=>setRelay(false)}><Relay/></Modal>}
    {devices && s && <Modal title={t('Devices','设备')+' · '+(others.length+1)} close={()=>setDevices(false)}>
      <div className="devices">
        {local && [local,...others].map((d,i)=>{
          const self = d.id===s?.id
          return <div className="device" key={d.id}>
            <span className={'avatar tone'+(i%4)}><Icon name={self?'laptop':'desktop'} size={19}/><i className={d.online && !d.removed?'online':''}/></span>
            <div className="name"><bdi title={d.name+' · '+d.id.slice(0,12)}>{d.name.replace(/\.local$/i,'') || d.name}</bdi>
              <small>{d.removed?t('Removed','已移除'):self?t('This computer','这台电脑'):d.online?t('Online','在线'):t('Offline','离线')}{others.filter(other=>other.name===d.name).length>1&&' · '+d.id.slice(0,6)}</small>
            </div>
            {s && !self && !archive && !s.removed && <button className="icon danger" title={t('Remove ','移除 ')+d.name} onClick={()=>{setDevices(false);setConfirm({owner:s.id,kind:'remove',device:d})}}><Icon name="close" size={15}/></button>}
          </div>
        })}
      </div>
      {canAdd&&<footer><button className="button primary" onClick={()=>{setDevices(false);open('add')}}><Icon name="plus"/>{addLabel}</button></footer>}
    </Modal>}
    <main className={split?'split':''}>
      <div className="work-area" inert={covered}>
      <div className="conversation">
      <header className="top">
        <button className="mobile icon" title={t('Devices','设备')} onClick={()=>setDrawer(true)}><Icon name="menu"/></button>
        <div className="title">
          {chats.current ? <ChatSwitcher page={archive?archiveLabel:library?t('Files','文件'):undefined} closeDrawer={()=>setDrawer(false)}/> :
            <h1>{archive?archiveLabel:library?t('Files','文件'):t('My devices','我的设备')}</h1>}
          <button className="connection" disabled={!s} title={t('Devices','设备')} onClick={()=>setDevices(true)}>{activity}</button>
        </div>
        <div className="conversation-tools">
          {(ready || archive) && <button className="icon search-toggle" title={t('Search messages','搜索消息')} onClick={()=>setQuery(query===undefined?'':undefined)}><Icon name="search" size={20}/></button>}
          {canAdd && <button className="icon" title={addLabel} onClick={()=>open('add')}><Icon name="plus" size={21}/></button>}
        </div>
      </header>
      {query!==undefined && <div className="search"><input autoFocus value={query} onChange={e=>setQuery(e.target.value)} type="search" placeholder={t('Search messages','搜索消息')} aria-label={t('Search messages','搜索消息')}/><button className="icon" onClick={()=>setQuery(undefined)} title={t('Close search','关闭搜索')}><Icon name="close"/></button></div>}
      {error ? <div className="center" role="alert"><Logo/><h2>{t('Connection interrupted','连接中断')}</h2><p>{describe(error,t)}</p><button className="button" onClick={()=>refresh(v=>v+1)}>{t('Retry','重试')}</button></div> :
      !s || !items ? <div className="center" role="status">{t('Loading…','加载中…')}</div> :
      !s.grouped && !archive ? <>
        <section className="center intro">
          <Illustration/>
          <h2>{pending?t('Finish pairing','完成配对'):t('Connect your computers','连接你的电脑')}</h2>
          <p>{pending?t('Keep the other computer online to check the result of your last attempt.', '请让另一台电脑保持在线，以查询上次的配对结果。') :
            s.attachments ? t('Send messages, photos and files on the same network. No account needed.', '无需账号，在同一局域网内互传消息、照片和文件。') :
            t('Send text between your devices on the same network. No account needed.', '无需账号，在同一局域网内互传文字。')}</p>
          <div className="choices">
            <button className="button primary" onClick={()=>open(pending||joining?'join':'add')}><Icon name={pending||joining?'link':'plus'}/>{joining&&!pending?joinLabel:actionLabel}</button>
            {!pending && !joining && <button className="button" onClick={()=>open('join')}><Icon name="link"/>{joinLabel}</button>}
          </div>
        </section>
        <div className="security"><Icon name="lock" size={15}/>{t('End-to-end encrypted','端到端加密')}</div>
      </> :
      <History active={tabs.active?.id} key={s.id+archive+s.removed+library} covered={covered} preview={preview?tabs.open:undefined} library={library} status={s} items={items} files={files} archive={archive} query={query||''} remove={message=>setConfirm({owner:s.id,kind:'delete',message})} notify={setToast}/>}
      {ready && s.removed && <div className="recovery"><p>{t('This computer was removed. Add it again from a trusted computer.', '这台电脑已被移除，请通过仍有权限的可信电脑重新配对。')}</p>
        <button className="button primary" onClick={()=>open('rejoin')}>{actionLabel}</button></div>}
      <StorageNotice report={files}/>
      {s?.grouped && !s.removed && <Composer key={s.id} status={s} suspended={covered} hidden={archive || library || !!error} sent={()=>setQuery(undefined)}/>}
      </div>
      </div>
      {!setting&&!!tabs.pages.length&&<div className={'preview-pane'+(tabs.active?' reading':'')}>
        <div className="tab-row">
          <TabBar tabs={tabs} home={library?t('Files','文件'):t('Messages','消息')} select={select} split={split}/>
          {wide&&tabs.active&&<button className="icon" title={expanded?t('Show conversation','显示聊天'):t('Expand preview','展开预览')} onClick={()=>setExpanded(!expanded)}><Icon name={expanded?'panel':'fit'}/></button>}
        </div>
        {tabs.active&&currentMessage&&<Viewer key={tabs.active.id} file={tabs.active} source={source} notify={setToast}
          remove={()=>setConfirm({owner:tabs.active!.device,kind:'delete',message:currentMessage})}/>}
      </div>}
      <Settings open={setting} status={s} systemZh={systemZh} back={()=>setSetting(false)}/>
      {toast && <div className="toast" role="status">{toast}</div>}
    </main>
    {pair && <Pair {...pair} active={pair.status.id===s?.id} close={()=>{setPair(undefined);refresh(v=>v+1)}} complete={finish}/>}
    {confirm && confirm.owner===s?.id && !s.removed && <ConfirmDialog choice={confirm} close={()=>setConfirm(undefined)} done={()=>{
      setToast(confirm.kind==='delete'?t('Message deleted','消息已删除'):t('Device removed','设备已移除'))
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
    {state==='ready'?<ChatWindow><App systemZh={systemZh} setLanguage={setLanguage}/></ChatWindow>:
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
