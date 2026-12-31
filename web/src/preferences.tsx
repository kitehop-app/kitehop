import {useEffect,useId,useState,useSyncExternalStore} from 'react'
import {localSwitch} from './clipboard'
import {shortcutLabel} from './capture/shortcut'
import {appLock,get,action,canCapture,hasCaptureKey,setPreference, type Preferences, type Status} from './api'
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
      {canCapture()&&<ScreenshotSettings/>}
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

const captureKey=localSwitch({get,action},'capture-key')
function ScreenshotSettings() {
  const t=useT()
  const hint=useId()
  const shortcut=shortcutLabel(document.documentElement.classList.contains('mac'))
  return <section className="screen-settings">
    <h2><Icon name="scissors" size={18}/>{t('Screenshot','截图')} <kbd>{shortcut}</kbd></h2>
    {hasCaptureKey()&&<ShortcutSwitch hint={hint}/>}
    <p id={hint}>{t('Click a window or drag to select an area. Add it to a message to review before sending.',
      '点选窗口或拖动框选。选「添加到消息」后，确认再发送。')}</p>
  </section>
}

function ShortcutSwitch({hint}:{hint:string}){
  const t=useT()
  const {setting,saving,error}=useSyncExternalStore(captureKey.subscribe,captureKey.read)
  return <>
    {setting?.available===false?<p>{t('Only the in-app shortcut is available.','仅支持窗口内快捷键。')}</p>:
      setting?<SettingSwitch label={t('Global screenshot shortcut','全局截图快捷键')}
      enabled={setting.enabled} change={captureKey.change} busy={!!saving} hint={hint}/>:
      !error&&<p role="status">{t('Loading…','加载中…')}</p>}
    {error==='load'&&<p role="alert">{t('Couldn’t load shortcut settings. Retrying…','未能读取快捷键设置，正在重试…')}</p>}
    {error==='save'&&<p role="alert">{t('Couldn’t confirm the change. Check the switch and try again.','未能确认更改，请检查开关状态后重试。')}</p>}
    {setting?.available&&(
      setting?.problem&&!setting.enabled?<p role="alert">{t('Shortcut disabled. Restart KiteHop to release the key for other apps.', '快捷键已关闭。请重启 KiteHop，让其他应用使用这个组合键。')}</p>:
      setting?.problem?<p role="alert">{t('This shortcut is unavailable. Check for conflicts, then switch it off and on to retry.',
        '系统快捷键不可用。请检查是否被其他应用占用，再关闭并重新开启。')}</p>:
      setting&&<p>{setting.enabled?t('Works in other apps while KiteHop is running in the tray.','KiteHop 在托盘运行时，也可以在其他应用中使用。'):
        t('Only works in the KiteHop window.','现在仅在 KiteHop 窗口内生效。')}</p>)}
  </>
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
