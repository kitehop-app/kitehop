import {useLayoutEffect,useRef,useState} from 'react'
import {hasWebPanel,openWebLink,webPanel} from './api'
import {Icon} from './art'
import type {PreviewPage,WebPage} from './formats'
import {useT} from './language'
import {useLifetime} from './live'
import {hiddenPanel,panelBounds,panelSync,watchCovers,type Navigation,type PanelStatus} from './webPanel'

export function useWebPanel(pages:PreviewPage[],active:WebPage|undefined,close:(id:string)=>void){
  const native=hasWebPanel()
  const area=useRef<HTMLDivElement>(null)
  const control=useRef<(action:Navigation)=>void>(undefined)
  const [states,set]=useState<Record<string,PanelStatus>>({})
  const ids=pages.filter(p=>'url' in p).map(p=>p.id).join(',')
  const id=active?.id,url=active?.url
  useLayoutEffect(()=>{
    if(!native)return
    const retained=ids?ids.split(','):[]
    set(old=>Object.keys(old).every(key=>retained.includes(key))?old:
      Object.fromEntries(Object.entries(old).filter(([key])=>retained.includes(key))))
    const sync=panelSync(webPanel,reply=>{
      if(!id)return
      if(reply.close){close(id);return}
      set(old=>{
        const state={...reply,url:reply.url||old[id]?.url||url!}
        return JSON.stringify(state)===JSON.stringify(old[id])?old:{...old,[id]:state}
      })
    })
    const target=area.current
    if(!id||!target||!url){
      sync.update(hiddenPanel(retained))
      return sync.cancel
    }
    const layout=(action:Navigation)=>{
      const bounds=!document.hidden&&target.isConnected&&!observer.covered&&
        panelBounds(target.getBoundingClientRect(),window.innerWidth,window.innerHeight)
      sync.update(bounds?{pages:retained,active:id,url,bounds,action}:hiddenPanel(retained))
    }
    const update=()=>layout('')
    const resize=new ResizeObserver(update)
    const observer=watchCovers(target,update)
    resize.observe(target)
    window.addEventListener('resize',update)
    document.addEventListener('visibilitychange',update)
    control.current=layout
    update()
    return ()=>{
      control.current=undefined
      window.removeEventListener('resize',update)
      document.removeEventListener('visibilitychange',update)
      observer.disconnect()
      resize.disconnect()
      sync.cancel()
    }
  },[native,id,url,ids,close])
  useLayoutEffect(()=>()=>{
    // Unmounting the chat (or the whole page) retires hidden views too.
    if(native)void webPanel(hiddenPanel([])).catch(()=>{})
  },[native])
  return {native,area,states,navigate:(action:Navigation)=>control.current?.(action)}
}

export function WebViewer({page,panel,notify}:{page:WebPage,panel:ReturnType<typeof useWebPanel>,notify:(s:string)=>void}){
  const t=useT()
  const life=useLifetime()
  const {native,navigate}=panel
  const state=panel.states[page.id]
  const url=state?.url||page.url
  const address=new URL(url)
  const error=state?.error
  const loading=native&&(!state||state.loading)
  const external=t('Open in browser','在浏览器中打开')
  async function open(){
    const signal=life.current
    if(!signal||signal.aborted)return
    try{await openWebLink(url,signal)}catch{
      if(!signal.aborted)notify(t('Could not open this link.','无法打开此链接。'))
    }
  }
  return <div className="viewer web-viewer" role="tabpanel" aria-label={address.host}>
    <div className="web-toolbar" role="group" aria-label={t('Web navigation','网页导航')}>
      {native&&<>
        <button className="icon" title={t('Back','后退')} disabled={!state?.back} onClick={()=>navigate('back')}><Icon name="back"/></button>
        <button className="icon" title={t('Forward','前进')} disabled={!state?.forward} onClick={()=>navigate('forward')}><Icon name="forward"/></button>
        <button className="icon" title={loading?t('Stop loading','停止加载'):t('Reload','刷新')} onClick={()=>navigate(loading?'stop':'reload')}>
          <Icon name={loading?'close':'rotate'} size={17}/>
        </button>
      </>}
      <div className="web-address" dir="ltr" title={url}>
        <Icon name="globe" size={15}/><span dir="rtl"><bdi dir="ltr">{address.origin}</bdi></span>
      </div>
      <button className="icon" title={external} onClick={()=>void open()}><Icon name="external" size={17}/></button>
    </div>
    <div className="viewport web-content" ref={panel.area} aria-busy={loading}>
      {(!native||error)?<div className="center" role="status">
        <Icon name="globe" size={32}/>
        <h2>{!native?t('Open this page in your browser','请在浏览器中查看此网页'):
          error==='download'?t('Downloads open in your browser','请在浏览器中下载文件'):
          error==='unavailable'?t('Web preview unavailable','网页预览不可用'):t('Could not load the page','无法载入网页')}</h2>
        <p dir="ltr">{url}</p>
        <div className="web-actions">
          {native&&error!=='download'&&<button className="button" onClick={()=>navigate('reload')}>{t('Try again','重试')}</button>}
          <button className="button primary" onClick={()=>void open()}><Icon name="external" size={16}/>{external}</button>
        </div>
      </div>:loading&&<div className="center" role="status">{t('Loading…','加载中…')}</div>}
    </div>
  </div>
}
