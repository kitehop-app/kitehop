import {useEffect, useRef, useState} from 'react'
import {fileName, type FileAction, type FileState, type Message} from './api'
import {Icon} from './art'
import {Modal} from './dialog'
import type {FileReport} from './feed'
import {describe, useT} from './language'
import {useAPI,useLifetime} from './live'

import {format,symbol} from './formats'
import {imageURL} from './reader'

export function bytes(size: number) {
  const units = ['B','KB','MB','GB','TB']
  let unit = 0
  while (size >= 1000 && unit < units.length-1) { size /= 1000; unit++ }
  return Number(size.toFixed(1)) + ' ' + units[unit]
}

export function FileLabel({name,size}: {name:string,size?:number}) {
  const t = useT()
  const label = fileName(name,t('Attachment','附件'))
  return <div className="file-label">
    <span className={'file-icon type '+format(name)}>{format(name)==='pdf'?'PDF':<Icon name={symbol(format(name))} size={21}/>}</span>
    <span><bdi title={label}>{label}</bdi><small>{size === undefined ? t('Size unknown','大小未知') : bytes(size)}</small></span>
  </div>
}

export function fileError(error:unknown, t:ReturnType<typeof useT>) {
  switch (error instanceof Error && error.message) {
    case 'busy': return t('Another transfer is in progress. Try again shortly.','有其他传输正在进行，请稍后重试。')
    case 'expired': return t('File access has changed. Check this device and try again.','文件访问权限已变化，请检查这台设备后重试。')
    case 'file_space': return t('Not enough disk space. Free up space and try again.','磁盘空间不足，请腾出空间后重试。')
    case 'file_exists': return t('A file already exists there. Choose another name or location.','目标已存在，请换一个保存路径。')
    case 'unavailable': return t('File unavailable. Bring a device with a complete copy online.','文件暂不可用，请让保留完整文件的设备上线。')
    case 'canceled': return t('Canceled','已取消')
    case 'caption': return t('Shorten the caption to 2,048 bytes or less.','请将说明缩短至 2048 字节以内。')
    case 'one_file': return t('Attach one file at a time.','一次只能添加一个附件。')
    case 'upload_stopped': return t('Upload stopped. Check your messages before sending again.','已停止上传。再次发送前，请先检查消息记录。')
    default: return describe(error,t)
  }
}

function canClear(file: FileState) {
  return !file.cleared && (file.complete || file.saved>0 || file.state==='downloading')
}

// Actions belong to this history, not its recycled rows. Scrolling a file
// offscreen must not dismiss a confirmation or cancel a native save dialog.
export function useFileActions(report: FileReport | undefined, notify:(text:string)=>void, devices:Map<string,string>, items:Message[], readOnly:boolean) {
  const t = useT()
  const {fileAction}=useAPI()
  const life = useLifetime()
  const active = useRef(false)
  const [busy,setBusy] = useState<string>()
  const [ask,setAsk] = useState<Message>()
  const target = ask && items.includes(ask) && report?.data?.files.get(ask.id)
  const valid = !readOnly && target && canClear(target)
  useEffect(()=>{
    if (ask && !valid) setAsk(undefined)
  },[ask,valid])
  async function run(id:string, verb: FileAction) {
    const file=report?.data?.files.get(id)
    if (!life.current || active.current || !report || !file) return
    if (readOnly && (verb!=='export'||!file.complete||file.cleared)) return
    const signal = AbortSignal.any([life.current,report.signal])
    if (signal.aborted) return
    active.current = true
    setBusy(id)
    setAsk(undefined)
    try {
      const result = await fileAction(report.device,id,verb,signal)
      if (signal.aborted) return
      if (verb === 'clear') notify(result === 'cleanup' ? t('Message kept. Disk cleanup pending.','消息已保留，磁盘空间待释放。') : t('Local copy cleared. Message kept.','已清理本机副本，消息仍保留。'))
      if (verb === 'export') notify(result === 'download' ? t('Download started','已开始保存') : t('File saved','文件已保存'))
    } catch (err) {
      if (!signal.aborted) notify(fileError(err,t))
    } finally {
      active.current = false
      if (!signal.aborted) { setBusy(undefined); report.reload() }
    }
  }
  const close = () => setAsk(undefined)
  const dialog = ask && target && valid && <Modal title={t('Clear local copy?','清理本机副本？')} close={close}>
    <blockquote><bdi>{fileName(ask.file!,t('Attachment','附件'))}</bdi></blockquote>
    <p>{t('KiteHop will keep the message and leave other devices unchanged. This computer won’t download the file again automatically.',
      '保留消息，不影响其他设备。这台电脑不会再自动下载此文件。')}</p>
    {!!target.holders?.length && <>
      <p>{t('Devices that reported a complete copy','报告有完整副本的设备')}</p>
      <ul className="copy-holders">{target.holders.map(id=><li key={id}><bdi>{devices.get(id) || id.slice(0,12)}</bdi></li>)}</ul>
    </>}
    <p className="warning">{target.holders?.length
      ? t('These copies may no longer be available.','这些副本不保证现在仍可获取。')
      : t('No other device has reported a complete copy. This may be the last copy.',
        '没有其他设备报告有完整副本。这可能是最后一份。')}
      {target.complete && t(' Save a copy first if you need this file.','如需保留，请先另存文件。')}</p>
    <footer><button className="button" onClick={close}>{t('Cancel','取消')}</button>
      <button className="button destructive" onClick={()=>void run(ask.id,'clear')}>{t('Clear local copy','清理本机副本')}</button></footer>
  </Modal>
  return {busy,run,ask:setAsk,dialog}
}

function stateText(file:FileState, data:NonNullable<FileReport['data']>, t:ReturnType<typeof useT>) {
  switch (file.state) {
    case 'ready': return t('On this computer','本机已保存')
    case 'cleared': return t('Local copy cleared','本机副本已清理')
    case 'manual': return (file.size ?? 0) > data.auto_limit
      ? t('Over '+bytes(data.auto_limit)+' · Download manually','超过 '+bytes(data.auto_limit)+'，请手动下载')
      : t('Download manually','请手动下载')
    case 'waiting': return file.holders?.length ? t('Queued','等待下载') : t('Waiting for a source','等待提供文件的设备上线')
    case 'downloading': return t('Downloading','正在下载')
    case 'space': return t('Not enough disk space. Free up space to continue.','磁盘空间不足，请腾出空间后继续。')
    case 'limit': return t('This download would exceed the '+bytes(data.limit)+' auto-download limit.','下载此文件将超过 '+bytes(data.limit)+' 自动下载上限。')
    case 'failed': return t('Download interrupted','下载中断')
  }
}

export function StorageNotice({report}: {report?:FileReport}) {
  const t = useT()
  const data = report?.data
  if (!data || data.usage < data.limit) return null
  return <p className="storage-notice" role="status">{t(
    bytes(data.usage)+' downloaded. Auto-download paused. Clear local copies or download manually.',
    '已下载 '+bytes(data.usage)+'，自动下载暂停。可清理本机副本或手动下载。'
  )}</p>
}

interface CardProps {
  message: Message
  devices: Map<string,string>
  report?: FileReport
  actions: ReturnType<typeof useFileActions>
  readOnly: boolean
  thumbnails:boolean
  preview?:(m:Message)=>void
}
export function FileCard({message,devices,report,actions,readOnly,thumbnails,preview}: CardProps) {
  const t = useT()
  const data = report?.data
  const id = message.id
  const file = data?.files.get(id)
  const partial = file && !file.complete && canClear(file)
  const holders = file?.holders || []
  const names = holders.map(h=>devices.get(h) || h.slice(0,12))
  const disabled = !!actions.busy
  const local=file?.complete && !file.cleared
  const show=!!(preview && local)
  const attention = file && ['limit','space','failed'].includes(file.state)
  return <div className="file-card" data-id={id} data-state={file?.state} aria-busy={actions.busy===id}>
    {show ? <button className="file-open" data-photo={id} onClick={()=>preview!(message)} title={t('Preview','预览')+' · '+message.file}>
      {thumbnails && format(message.file!)==='image' && file.size && file.size<=8*1024*1024 ?
        <Thumbnail key={report!.device+id} device={report!.device} id={id} name={message.file!} size={file.size}/> : null}
      <span className="file-head"><FileLabel name={message.file!} size={file.size}/><span className="open-hint"><Icon name="eye" size={15}/>{t('Preview','预览')}</span></span>
    </button>: <FileLabel name={message.file!} size={file?.size}/>}
    {(!readOnly||report) && (file && data ? <>
      {!readOnly ? <div className="copy-info"><small className={attention?'file-warning':''}>{stateText(file,data,t)}
        {partial && ' · '+bytes(file.saved)+(file.size?' / '+bytes(file.size):'')}
      </small>
      {partial && <progress max={file.size || 1} value={file.size ? file.saved : undefined} aria-label={t('Download progress','下载进度')}/>}
      <small className="holders" title={names.join(', ')}>
        {names.length ? (file.complete&&!file.cleared?t('Also on '+names.length+' '+(names.length===1?'device':'devices'),'另有 '+names.length+' 台设备有副本'):t('Available on '+names.length+' '+(names.length===1?'device':'devices'),names.length+' 台设备有副本'))
          : t('No other copies reported','暂无其他设备报告有副本')}</small></div>
      : !local&&<small>{t('No complete copy on this computer','本机没有完整副本')}</small>}
      {(!readOnly||local)&&<div className="file-actions">
        {local ? <button className="file-save" disabled={disabled} onClick={()=>void actions.run(id,'export')}>
          <Icon name="save" size={16}/>{t('Save as…','另存为…')}</button> :
          file.state !== 'downloading' && <button className="file-fetch" disabled={disabled} onClick={()=>void actions.run(id,'fetch')}>
            <Icon name="down" size={16}/>{partial ? t('Resume','继续下载') : t('Download','下载')}</button>}
        {!readOnly&&canClear(file) && <button className="file-clear" disabled={disabled} onClick={()=>actions.ask(message)}>{t('Clear local copy','清理本机副本')}</button>}
      </div>}
    </> : report && !report.pending ? <button className="file-retry" onClick={report.reload}>{t('Reload file details','重新获取文件信息')}</button>
      : <small>{t('Checking file…','正在查询文件…')}</small>)}
  </div>
}

export function Thumbnail({device,id,name,size}:{device:string,id:string,name:string,size:number}){
  const api=useAPI()
  const [url,set]=useState<string>()
  const owner=useRef<AbortController>(null)
  useEffect(()=>{
    const ctl=owner.current=new AbortController()
    set(undefined)
    void imageURL(api,{device,id,name,size},ctl.signal).then(u=>{if(!ctl.signal.aborted)set(u)}).catch(()=>{})
    return ()=>ctl.abort()
  },[api,device,id,name,size])
  return url?<img key={url} alt={name} loading="lazy" draggable={false} src={url}
    onLoad={e=>{e.currentTarget.dataset.ready=''}}
    onError={()=>{owner.current?.abort();set(undefined)}}/>:null
}
