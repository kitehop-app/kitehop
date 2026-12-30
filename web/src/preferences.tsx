import {useEffect,useId,useState} from 'react'
import {appLock,setPreference, type Preferences, type Status} from './api'
import {Icon} from './art'
import {Relay,SettingSwitch} from './relay'
import {describe, useT} from './language'
import {useLifetime} from './live'
import pdfLicense from 'pdfjs-dist/LICENSE?raw'
import markedLicense from '../node_modules/marked/LICENSE?raw'
import mathLicense from '../node_modules/katex/LICENSE?raw'

type Field = keyof Preferences
interface Option<K extends Field> {
  value: Preferences[K]
  label: string
  example?: string
}

function useChoices(systemZh: boolean) {
  const t = useT()
  const system = t('Follow system','跟随系统')
  const current = systemZh ? '简体中文' : 'English'
  return {
    language: {
      title: t('Language / 语言','语言 / Language'),
      options: [
        {value:'system', label:system, example:current},
        {value:'zh', label:'简体中文'},
        {value:'en', label:'English'},
      ],
    },
    preview: {
      title: t('Notification preview','通知预览'),
      options: [
        {value:'private', label:t('Private','隐私'), example:t('New message','有新消息')},
        {value:'source', label:t('Source only','仅来源'), example:t('New message from MacBook Pro','来自 MacBook Pro 的新消息')},
        {value:'full', label:t('Full preview','完整预览'), example:t('MacBook Pro: Bring your camera tomorrow.','MacBook Pro：明天记得带相机。')},
      ],
    },
  } satisfies {[K in Field]: {title:string, options:Option<K>[]}}
}

export function Settings({open,status,systemZh,back}: {open:boolean,status?:Status,systemZh:boolean,back:()=>void}) {
  const t=useT()
  const choices=useChoices(systemZh)
  const prefs=status?.preferences
  const life=useLifetime()
  const [error,setError]=useState<unknown>()
  const [busy,setBusy]=useState(false)
  async function choose(field:Field,value:Preferences[Field]){
    const signal=life.current
    if(!signal||signal.aborted||busy)return
    setBusy(true);setError(null)
    // A preference is local to this installation and survives navigation.
    try{await setPreference(field,value,AbortSignal.timeout(8000))}
    catch(err){if (!signal.aborted)setError(err)}
    finally{if(!signal.aborted)setBusy(false)}
  }
  if(!open||!status)return null
  return <section className="settings-page">
    <header className="top"><button className="icon" onClick={back} title={t('Back','返回')}><Icon name="previous"/></button>
      <h1>{t('Settings','设置')}</h1></header>
    <div className="settings-scroll"><div className="settings-inner">
      {document.documentElement.classList.contains('mac')&&<MacAppLock/>}
      {!prefs ? <p>{t('Update and restart KiteHop to change these settings.','请更新并重启 KiteHop 以修改设置。')}</p> :
        (['language','preview'] as const).map(field=><section key={field}>
          <h2><Icon name={field==='language'?'globe':'bell'} size={18}/>{choices[field].title}</h2>
          <div className="option-list" aria-busy={busy}>
            {choices[field].options.map(({value,label,example})=>{
              const current=value===prefs[field]
              const hint=example?'setting-'+field+'-'+value:undefined
              return <button key={value} data-value={value} aria-disabled={busy} aria-pressed={current}
                aria-label={label} aria-describedby={hint} onClick={()=>void choose(field,value)}>
                <span>{label}{example&&<small id={hint}>{example}</small>}</span>
                <i>{current&&<Icon name="check" size={14}/>}</i>
              </button>
            })}
          </div>
          <p>{field==='language'?t('Only on this computer.','仅影响这台电脑。'):
            t('Turn notifications on in the tray. Full previews can appear on your lock screen.','从托盘菜单开启通知。完整预览可能在锁屏时显示消息正文。')}</p>
        </section>)}
      {!!error&&<p role="alert">{describe(error,t)}</p>}
      <section>
        <h2><Icon name="relay" size={18}/>{t('Clipboard relay','剪贴板接力')}</h2>
        <Relay/>
      </section>
      <details className="licenses"><summary>PDF.js · Apache License 2.0</summary><pre>{pdfLicense}</pre></details>
      <details className="licenses"><summary>Marked · MIT</summary><pre>{markedLicense}</pre></details>
      <details className="licenses"><summary>KaTeX · MIT</summary><pre>{mathLicense}</pre></details>
    </div></div>
  </section>
}

function MacAppLock() {
  const t=useT()
  const hint=useId()
  const life=useLifetime()
  const [enabled,setEnabled]=useState<boolean|'failed'>()
  const [busy,saving]=useState(false)
  const [error,report]=useState<string>()
  const [revision,reload]=useState(0)
  useEffect(()=>{
    const reader=new AbortController()
    const timer=setTimeout(()=>{reader.abort();setEnabled('failed');report('timeout')},8000)
    void appLock(reader.signal).then(value=>{
      if(!reader.signal.aborted)setEnabled(value)
    }).catch(err=>{
      if(!reader.signal.aborted){setEnabled('failed');report(err instanceof Error?err.message:'service')}
    }).finally(()=>clearTimeout(timer))
    return ()=>{clearTimeout(timer);reader.abort()}
  },[revision])

  async function change(next:boolean) {
    const signal=life.current
    if(!signal || signal.aborted || busy)return
    saving(true)
    report(undefined)
    try {
      const confirmed=await appLock(signal,next)
      if(!signal.aborted)setEnabled(confirmed)
    } catch(err) {
      if(signal.aborted)return
      const code=err instanceof Error?err.message:'service'
      report(code)
      if(code!=='lock_cancelled'){
        // A lost reply may have followed a successful native write.
        setEnabled(undefined)
        reload(n=>n+1)
      }
    } finally {
      if(!signal.aborted)saving(false)
    }
  }
  if(error==='not_found')return null
  const notice=error==='lock_cancelled'?t('Authentication cancelled. No change made.','已取消验证，设置未更改。'):
    error==='lock_busy'?t('Finish the current verification first.','请先完成当前验证。'):
    error==='lock_unavailable'?t('Check Touch ID or your Mac login password in System Settings.','请在系统设置中检查触控 ID 或 Mac 登录密码。'):
    error==='lock_storage'?t('Couldn’t save the app lock setting.','无法保存应用锁设置。'):
    t('Couldn’t confirm the app lock setting.','无法确认应用锁状态。')
  return <section>
    <h2><Icon name="lock" size={18}/>{t('App lock','应用锁')}</h2>
    {typeof enabled==='boolean' ? <SettingSwitch label={t('Unlock with Touch ID','使用触控 ID 解锁')}
      hint={hint} enabled={enabled} busy={busy} change={change}/> :
      enabled==='failed'?<button className="button" onClick={()=>{setEnabled(undefined);report(undefined);reload(n=>n+1)}}>{t('Retry','重试')}</button>
      :<p role="status">{t('Loading…','加载中…')}</p>}
    {error&&<p role="status">{notice}</p>}
    <div id={hint}>
      <p>{t('After you close the window, hide KiteHop or lock your Mac, use Touch ID or your Mac login password to reopen it.',
        '关闭窗口、隐藏 KiteHop 或锁定 Mac 后，再次打开需使用触控 ID 或 Mac 登录密码。')}</p>
      <p>{t('This protects the app window on this Mac. Background sync and clipboard relay can keep running.',
        '仅保护这台 Mac 上的应用窗口。后台同步和已开启的剪贴板接力会继续运行。')}</p>
    </div>
  </section>
}
