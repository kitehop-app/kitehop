import {lazy, memo, Suspense, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore} from 'react'
import {useVirtualizer} from '@tanstack/react-virtual'
import {anchorHistoryResize} from './historyScroll'
import {useImageMenu} from './imageMenu'
import {DraftTile} from './DraftTile'
import {sendAttachments} from './attachments'
import {Screen} from './Screen'
import {chatName,useChats} from './chats'
import {useAPI, useLifetime} from './live'
import {fileName,holderNames, type Status, type Message} from './api'
import type {FileReport} from './feed'
import {Modal} from './dialog'
import {albumRows,nearby,attachmentView,format,hasFilters,matchesSearch,type Search} from './formats'
import './formatting.css'
import {FileCard, FileLabel, fileError, Thumbnail, useFileActions} from './files'
import {Language, useT, describe} from './language'
import {Icon, Illustration} from './art'

const Formatted=lazy(()=>import('./MessageBody').catch(()=>({default:({text}:{text:string})=>text})))
type OpenLink=(message:string,url:string)=>void
const MessageBody=memo(function MessageBody({text,collapsed,id,openLink}:{text:string,collapsed:boolean,id:string,openLink:OpenLink}) {
  // A preview can end in the middle of a code fence or formula. Only parse
  // complete messages, and never split a surrogate pair at the cutoff.
  const body=collapsed?text.slice(0,4096).replace(/[\uD800-\uDBFF]$/,'')+'…':text
  const markup=!collapsed&&text.length<=16384 && /[\n#*~_\u0060>\[$\\|+@-]|^\s*\d{1,9}[.)] |https?:\/\/|www\./i.test(text)
  return <div className="message-body" dir="auto">
    {markup?<Suspense fallback={text}><Formatted text={text} openLink={url=>openLink(id,url)}/></Suspense>:body}
  </div>
})

interface HistoryProps {
  addDevice?:()=>void
  active?:string
  items: Message[]
  status: Status
  archive: boolean
  library:boolean
  covered:boolean
  preview?:(m:Message)=>void
  openLink:OpenLink
  files?: FileReport
  query?: Search
  focus?: {message:string}
  remove?: (m: Message) => void
  notify: (text: string) => void
}
function day(ms:number) {
  return new Date(ms).toDateString()
}

const compact=matchMedia('(max-width: 500px)')
function trackWidth(change:()=>void) {
  compact.addEventListener('change',change)
  return ()=>compact.removeEventListener('change',change)
}

export function History({addDevice,active,items,status,archive,query,focus,files,remove,notify,library,covered,preview,openLink}:HistoryProps) {
  const narrow=useSyncExternalStore(trackWidth,()=>compact.matches)
  const thumbnails=!covered && !(library && narrow)
  const zh = useContext(Language)
  const t = useT()
  const names = useMemo(()=>holderNames(status.devices),[status.devices])
  const noFiles=archive || status.removed || !status.attachments
  const readOnly=noFiles || !remove
  const actions = useFileActions(files,notify,names,items,readOnly)
  const [below,setBelow] = useState(false)
  const [expanded,setExpanded] = useState<string>()
  const list = useRef<HTMLDivElement>(null)
  const searching=!!query&&hasFilters(query)
  const filtered = useMemo(() => {
    if(!query || !hasFilters(query))return items
    const results=items.filter(matchesSearch(query))
    return library?results.reverse():results
  },[items,query,library])
  const [details,showDetails]=useState<string>()
  const compactFiles=!library && !noFiles && !!preview
  const pictures=useImageMenu({
    notify,busy:!!actions.busy,
    lookup:id=>{
      const file=files?.data?.files.get(id)
      if(!files||!preview||noFiles||covered||!file?.complete||file.cleared)return
      const name=filtered.find(m=>m.id===id)?.file
      if(name)return {device:files.device,id,name,size:file.size??file.saved,signal:files.signal}
    },
    save:id=>void actions.run(id,'export'),
    remove:remove?id=>{const m=filtered.find(m=>m.id===id);if(m)remove(m)}:undefined
  })
  const rows=useMemo(()=>albumRows(filtered,compactFiles&&!searching?files?.data?.files:undefined),[filtered,compactFiles,searching,files?.data?.files])
  const authors = useMemo(()=>new Map(status.devices.map(d=>[d.id,d])),[status.devices])
  const locale = zh ? 'zh-CN' : 'en'
  const dates = useMemo(()=> new Intl.DateTimeFormat(locale,{dateStyle:'medium'}),[locale])
  const times = useMemo(()=> new Intl.DateTimeFormat(locale,{hour:'2-digit',minute:'2-digit'}),[locale])
  const itemKey = useCallback((i:number) => archive ? i + '-' + rows[i][0].id : rows[i][0].id, [archive,rows])
  const bottomThreshold = 90
  const virtual = useVirtualizer({
    count: rows.length, getScrollElement: () => list.current, estimateSize: () => 98,
    getItemKey: itemKey,
    overscan: 6, anchorTo:library?'start':'end', followOnAppend:library?false:'auto', scrollEndThreshold: bottomThreshold,
  })
  useLayoutEffect(()=>{
    virtual.shouldAdjustScrollPositionOnItemSizeChange=library?undefined:anchorHistoryResize
  },[virtual,library])
  const populated = rows.length > 0
  const detail=details && !covered && !noFiles ? items.find(item=>item.id===details && item.file) : undefined
  useLayoutEffect(()=>{if(details&&!detail)showDetails(undefined)},[details,detail])
  const jump = useCallback(() => {
    setBelow(false)
    if (populated) {if(library) virtual.scrollToOffset(0); else virtual.scrollToEnd()}
  }, [populated,virtual,library])
  const {arrived,entries}=useChats()
  const [highlight,mark]=useState<string>()
  useLayoutEffect(jump, [jump,query?.text.trim()||'',query?.kind,query?.date])
  useLayoutEffect(()=>{
    if(!focus)return
    arrived()
    const index=rows.findIndex(group=>group.some(item=>item.id===focus.message))
    if(index===-1){notify(t('Message no longer available','消息已不可用'));return}
    virtual.scrollToIndex(index,{align:'center'})
    mark(focus.message)
  },[focus,rows,virtual,notify,t,arrived])
  useEffect(()=>{
    if(!highlight)return
    const timer=setTimeout(()=>mark(undefined),2400)
    return ()=>clearTimeout(timer)
  },[highlight])
  const height = virtual.getTotalSize()
  useLayoutEffect(() => {
    const el = list.current
    setBelow(!!el && el.scrollHeight-el.clientHeight-el.scrollTop > bottomThreshold)
  }, [height,filtered.length])

  async function copy(text:string) {
    try {
      await navigator.clipboard.writeText(text)
      notify(t('Copied','已复制'))
    } catch { notify(describe(Error('clipboard'),t)) }
  }
  function copyPhoto(item:Message,labelled=false) {
    const state=files?.data?.files.get(item.id)
    const enabled=!!preview && !noFiles && !!state?.complete && !state.cleared
    const title=enabled?t('Copy image','复制图片'):t('No local image to copy','本机没有可复制的图片')
    return <button className="message-copy" title={title} disabled={!enabled||pictures.copying}
      onClick={e=>pictures.copyFrom(item.id,e.currentTarget.closest<HTMLElement>('.file-card')||e.currentTarget)}>
      <Icon name="copy" size={15}/>{labelled&&t('Image','图片')}
    </button>
  }
  const justFiles=library&&!query?.text.trim()&&!query?.date
  if(!populated&&archive&&!searching&&entries.some(chat=>chat.hidden))return <div className="center" role="status">
    <Illustration/>
    <h2>{t('Select an archived device group','选择已存档的设备组')}</h2>
    <p>{t('Choose a device group under Local archive to read its messages and view files saved on this computer.',
      '从左侧「本机存档」选择设备组，查看这台电脑上保留的消息和附件。')}</p>
  </div>
  if (!populated && addDevice && !archive && !searching && !library) return <div className="center">
    <Illustration/>
    <h2>{t('Just this computer for now','目前只有这台电脑')}</h2>
    <p>{t('Add a device on the same network to share notes and files. You can also write a note here now.',
      '添加同一网络下的设备，互传消息和文件。也可以先在这里记点东西。')}</p>
    <button type="button" className="button primary" onClick={addDevice}><Icon name="plus" size={17}/>{t('Add a device','添加设备')}</button>
  </div>
  if (!populated) return <div className="center" role="status">
    <Illustration/>
    <h2>{!remove&&!archive&&!searching?t('No local history','暂无本机记录'):justFiles?t('No files yet','暂无文件'):searching ? t('No matching messages','没有匹配的消息') : archive ? t('No archived messages','暂无存档消息') : t('Send your first note','发送第一条消息')}</h2>
    <p>{!remove&&!archive&&!searching?t('This device group has been dissolved.','此设备组已解散。'):justFiles?t('Files you send and receive appear here.','收发的文件会在这里显示。'):searching ? t('Try a different keyword or remove a filter.', '换个关键词，或移除筛选条件。') : archive ? t('After re-pairing, old history is kept here for viewing on this computer only.', '重新配对后，旧历史仅保留在这台电脑上，可在这里查看。') :
      status.devices.filter(d=>d.current).length > 1 ? t('Your devices will pick it up when they come online.', '设备上线后会自动收到这条消息。') : t('Type a note below or add another device to sync your messages.', '在下方写一条消息，或添加另一台设备来同步消息。')}</p>
  </div>
  return <div className={library?'timeline library':'timeline'} {...pictures.events}>
    {pictures.menu}
    <div className="scroll" tabIndex={0} ref={list} onScroll={e=>{
      const el = e.currentTarget
      setBelow(el.scrollHeight-el.clientHeight-el.scrollTop > bottomThreshold)
    }} aria-label={t('Message history','消息记录')}>
      <div className="thread" style={{height}}>
        {virtual.getVirtualItems().map(row => {
          const messages=rows[row.index]
          const m=messages[0]
          const own = m.author === status.id
          const d = authors.get(m.author)
          const sender = names.get(m.author)?.replace(/\.local$/i,'')||d?.name || t('Device','设备') + ' ' + m.author.slice(0,8)
          const previous=rows[row.index-1]?.at(-1)
          const dateStart=!previous || day(m.time_ms)!==day(previous.time_ms)
          const grouped=!library&&previous&&nearby(previous,m)
          const file=files?.data?.files.get(m.id)
          const view=compactFiles?attachmentView(m,file):'details'
          const attachment=view==='details' && !!m.file
          const imageCopy=view!=='image' && !!m.file && format(m.file)==='image'
          const phone=/iphone|pixel|android|手机/i.test(sender)
          const detailButton=(item:Message)=><button className="icon details" title={t('File details','文件详情')+' · '+item.file} onClick={()=>showDetails(item.id)}><Icon name="more" size={17}/></button>
          const text = m.text || ''
          const long = text.length > 4096
          const open = expanded === row.key
          return <article key={row.key} data-index={row.index} ref={virtual.measureElement} className={(own?'mine ':'')+(grouped?'grouped ':'')+(highlight&&messages.some(item=>item.id===highlight)?'found':'')} style={{transform:'translateY('+row.start+'px)'}}>
            {dateStart && <div className="day">{day(m.time_ms)===day(Date.now())?t('Today','今天'):dates.format(m.time_ms)}</div>}
            {!grouped&&<div className="meta">
              <span className={'sender '+(own?'self':phone?'phone':'remote')}><Icon name={own?'laptop':phone?'phone':'desktop'} size={15}/></span>
              <bdi title={sender}>{sender}{own&&t(' · You',' · 本机')}</bdi>{(m.author_removed || d?.removed) && t(' · removed',' · 已移除')}<time dateTime={new Date(m.time_ms).toISOString()}>{times.format(m.time_ms)}</time></div>}
            {view==='image' && <div className={'album count-'+messages.length}>
              {messages.map(item=><div className="file-card" data-id={item.id} data-state="ready" key={item.id}>
                <button className="file-open" data-photo={item.id} aria-pressed={active===item.id} title={t('Preview','预览')+' · '+item.file}
                  onClick={()=>preview?.(item)}>
                  <span className="fallback"><Icon name="image"/><bdi>{item.file}</bdi></span>
                  {thumbnails&&files&&<Thumbnail device={files.device} id={item.id} name={item.file!} size={files.data!.files.get(item.id)!.size!}/>}
                  {active===item.id&&<span className="viewing"><Icon name="eye" size={14}/></span>}
                </button>
                {detailButton(item)}
                {copyPhoto(item)}
              </div>)}
            </div>}
            {view==='compact' && <div className="line" title={grouped?times.format(m.time_ms):undefined}>
              <div className="compact-file">
                <div className="file-card" data-id={m.id} data-state="ready">
                  <button className="file-open" data-photo={m.id} aria-pressed={active===m.id} title={t('Preview','预览')+' · '+m.file} onClick={()=>preview?.(m)}>
                    <FileLabel name={m.file!} size={file?.size}/><Icon name={active===m.id?'eye':'next'} size={15}/>
                  </button>
                  {detailButton(m)}
                </div>
              </div>
            </div>}
            {(view==='details' || text) && <div className="line" title={grouped?times.format(m.time_ms):undefined}>
              <div className={attachment?'bubble attachment':'bubble'}>
                {attachment && <FileCard thumbnails={thumbnails} preview={preview} message={m} devices={names} report={files} actions={actions} readOnly={readOnly}/>}
                {text && <MessageBody text={text} collapsed={long && !open} id={m.id} openLink={openLink}/>}
                {long && <button className="expand" onClick={()=>setExpanded(open?undefined:String(row.key))}>{open?t('Show less','收起'):t('Read more','展开全文')}</button>}
              </div>
            </div>}
            {(text||view!=='image')&&<div className="message-actions">
              {text&&<button className="message-copy" title={t('Copy original text','复制原文')} onClick={()=>void copy(text)}>
                <Icon name="copy" size={15}/>{imageCopy&&t('Text','文字')}
              </button>}
              {imageCopy?copyPhoto(m,!!text):!text&&m.file&&<button className="message-copy" title={t('Copy file name','复制文件名')}
                  onClick={()=>void copy(fileName(m.file!,t('Attachment','附件')))}><Icon name="copy" size={15}/></button>}
              {!archive&&remove&&!status.removed&&<button className="icon danger" title={t('Delete message','删除消息')}
                onClick={()=>remove(m)}><Icon name="trash" size={15}/></button>}
            </div>}
          </article>
        })}
      </div>
    </div>
    {!library && below && <button className="icon bottom" title={t('Latest message','最新消息')} onClick={jump}><Icon name="down"/></button>}
    {detail&&!actions.dialog&&<Modal title={t('File details','文件详情')} close={()=>showDetails(undefined)}>
      <FileCard message={detail} devices={names} report={files} actions={actions} readOnly={readOnly} thumbnails={false}
        preview={preview?m=>{showDetails(undefined);preview(m)}:undefined}/>
      {remove&&<footer>
        <button className="button danger" onClick={()=>{showDetails(undefined);remove(detail)}}>{t('Delete message','删除消息')}</button>
      </footer>}
    </Modal>}
    {actions.dialog}
  </div>
}

const tileIDs=new WeakMap<File,number>()
let tileSerial=0
function tileKey(file:File) {
  let key=tileIDs.get(file)
  if(key===undefined){key=++tileSerial;tileIDs.set(file,key)}
  return key
}

export function Composer({sent,hidden,status,suspended}: {sent:()=>void,hidden:boolean,status:Status,suspended:boolean}) {
  const t = useT()
  const {action,upload}=useAPI()
  const {drafts,current,entries}=useChats()
  const recipient=current&&chatName(current,t,entries)
  const draftKey=(current?.id||'')+'/'+status.id
  const [text,setText] = useState(()=>drafts.get(draftKey)?.text||'')
  const [files,setFiles] = useState<File[]>(()=>drafts.get(draftKey)?.files||[])
  const attached = files.length > 0
  const [error,setError] = useState<unknown>(()=>drafts.get(draftKey)?.stopped?Error('upload_stopped'):null)
  useLayoutEffect(()=>{
    const stopped=error instanceof Error && error.message==='upload_stopped'
    if(text||files.length)drafts.set(draftKey,{text,files,stopped})
    else drafts.delete(draftKey)
  },[text,files,drafts,draftKey,error])
  const [dragging,setDragging] = useState(false)
  const [batchSize,setBatchSize] = useState<number>()
  const sending = batchSize !== undefined
  const input = useRef<HTMLTextAreaElement>(null)
  const picker = useRef<HTMLInputElement>(null)
  const pending = useRef<AbortController | null>(null)
  const life = useLifetime()
  useLayoutEffect(()=>()=>{
    if (!pending.current) return
    pending.current.abort()
    const draft=drafts.get(draftKey)
    if (draft?.files.length) drafts.set(draftKey,{...draft,stopped:true})
  },[drafts,draftKey])
  useLayoutEffect(()=>{
    const el = input.current
    if (!el) return
    el.style.height = '0'
    el.style.height = Math.min(el.scrollHeight,160)+'px'
  },[text,hidden])
  const attach = useCallback((files:FileList|File[])=>{
    if (!files.length || pending.current || !status.attachments || hidden) return
    // FileList is live and the picker is cleared immediately after this call.
    const added = Array.from(files, file=>new File([file],file.name,{type:file.type,lastModified:file.lastModified}))
    setFiles(current=>current.concat(added))
    setError(null)
    input.current?.focus()
  },[status.attachments,hidden])
  useEffect(()=>{
    if (suspended || hidden || !status.attachments) {
      setDragging(false)
      return
    }
    function acceptsFiles() {
      return !pending.current && !document.querySelector('dialog[open]')
    }
    function over(e:DragEvent) {
      if (!e.dataTransfer?.types.includes('Files')) return
      const accepts = acceptsFiles()
      e.dataTransfer.dropEffect = accepts ? 'copy' : 'none'
      setDragging(accepts)
    }
    function leave(e:DragEvent) {
      if (!e.relatedTarget) setDragging(false)
    }
    function drop(e:DragEvent) {
      setDragging(false)
      if (!e.dataTransfer?.types.includes('Files')) return
      if (acceptsFiles()) attach(e.dataTransfer.files)
    }
    function paste(e:ClipboardEvent) {
      if (!acceptsFiles() || !e.clipboardData?.files.length || e.target instanceof HTMLInputElement) return
      e.preventDefault()
      attach(e.clipboardData.files)
    }
    window.addEventListener('dragover',over)
    window.addEventListener('dragleave',leave)
    window.addEventListener('drop',drop)
    window.addEventListener('paste',paste)
    return ()=>{
      window.removeEventListener('dragover',over)
      window.removeEventListener('dragleave',leave)
      window.removeEventListener('drop',drop)
      window.removeEventListener('paste',paste)
    }
  },[attach,hidden,status.attachments,suspended])
  // Keep the draft in this identity's component, with no editable controls
  // mounted while a read-only archive or connection error is visible.
  const uploading = sending && attached && <><span role="status">{batchSize>1?
    t('Sending ','正在发送 ')+(batchSize-files.length+1)+' / '+batchSize:t('Uploading…','正在上传…')}</span>
    <button type="button" className="cancel-upload" onClick={()=>pending.current?.abort()}>{t('Cancel','取消')}</button></>
  if (hidden) return uploading ? <div className="upload-status">{uploading}</div> : null
  async function send() {
    const owner = life.current
    if (!owner || owner.aborted || pending.current || !(attached || text.trim())) return
    if (!attached && new TextEncoder().encode(text).length > 1048576) {setError(Error('text')); return}
    if (attached && !status.attachments) return
    const request = pending.current = new AbortController()
    const signal = AbortSignal.any([owner,request.signal])
    setBatchSize(files.length)
    setError(null)
    try {
      if (attached) {
        await sendAttachments(status.id,{text,files},signal,upload,remaining=>{
          // A group switch can unmount the editor before React paints.
          if (remaining.files.length) drafts.set(draftKey,remaining)
          else drafts.delete(draftKey)
          setText('')
          setFiles(remaining.files)
          if (input.current && remaining.files.length===files.length-1) sent()
        })
      } else {
        await action('messages',signal,{text})
        if (!signal.aborted) setText(current=>current===text?'':current)
      }
      if (signal.aborted) return
      if (input.current) {
        input.current.focus()
        if (!attached) sent()
      }
    } catch (err) {
      if (!signal.aborted) setError(err)
    } finally {
      pending.current = null
      if (!owner.aborted) {
        if (request.signal.aborted) setError(Error('upload_stopped'))
        setBatchSize(undefined)
      }
    }
  }
  const label = t('Attach files or photos','添加文件或照片')
  const caption = files.length>1?t('Add a caption to the first file…','为第一个文件添加说明…'):t('Add a caption…','添加说明…')
  const sendLabel = files.length>1?t('Send '+files.length+' files','发送 '+files.length+' 个文件'):
    attached?t('Send attachment','发送附件'):t('Send message','发送消息')
  return <div className="composer-area">
    {dragging && <div className="drop-file"><Icon name="attach" size={32}/>{t('Drop files to attach them','松开即可添加附件')}</div>}
    {!!error && <p role="alert" className="warning">{attached || status.attachments ? fileError(error,t) : describe(error,t)}</p>}
    <form className="composer" onSubmit={e=>{e.preventDefault();if (!attached) void send()}}>
      {uploading ? <div className="attachment-draft upload-draft">
        <FileLabel name={files[0].name} size={files[0].size}/>{uploading}
      </div> : attached && <div className="attachment-queue" role="list" aria-label={t('Attachments','附件')}>
        {files.map(file=><DraftTile file={file} key={tileKey(file)} remove={()=>{
          setFiles(current=>current.filter(item=>item!==file))
          setError(null)
          input.current?.focus()
        }}/>)}
      </div>}
      {status.attachments && <>
        <input ref={picker} type="file" multiple hidden aria-label={label} onChange={e=>{
          if (e.target.files) attach(e.target.files)
          e.target.value = ''
        }}/>
        <button type="button" className="icon attach" title={label} disabled={sending} onClick={()=>picker.current?.click()}><Icon name="attach" size={21}/></button>
        {!suspended&&<Screen disabled={sending} attach={image=>attach([image])}/>}
      </>}
      <textarea ref={input} value={text} rows={1} readOnly={attached && sending} onChange={e=>{setText(e.target.value);setError(null)}}
        placeholder={attached?caption:recipient?t('Send to '+recipient+'…','发到'+recipient+'…'):t('Write a message…','输入消息…')} aria-label={attached?t('Caption','说明'):t('Message','消息')}
        onKeyDown={e=>{
          if (!attached && e.key==='Enter' && !e.shiftKey && !e.nativeEvent.isComposing && e.keyCode!==229) {
            e.preventDefault()
            void send()
          }
        }}/>
      <button type={attached?'button':'submit'} onClick={attached?()=>void send():undefined}
        className="send" title={sendLabel} aria-label={sendLabel} disabled={!(attached || text.trim()) || sending}>
        {files.length>1&&!sending&&<span>{files.length}</span>}<Icon name="up" size={20}/>
      </button>
    </form>
  </div>
}
