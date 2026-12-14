export {}
type Item = {
  ID:number; URL:string; Site:string; Name:string; Spec:string; Area:string; Minutes:number
  Due:number; Checked:number; Paused:boolean; Status:string; Detail:string; LastKnown:string
}
type State = {
  Watches:Item[]; Accounts:Record<string,{Status:string,Target:number}>
  Events:Array<{ID:number,Text:string,At:number,Site:string,Delivery:string,Link:string}>
  Push:boolean; Manual:null|{Site:string,Until:number,Target:number}; CanControl:boolean; Busy:boolean
}
const sites:Record<string,string[]> = { jd:['京东','JD'], tb:['淘宝 / 天猫','淘'], pdd:['拼多多','拼'], dy:['抖音商城','抖'] }
const titles:Record<string,string> = {available:'有货',soldout:'缺货',verify:'待验证',unknown:'待确认',waiting:'待检查',paused:'已暂停',pending:'待登录'}
const $ = <T extends HTMLElement=HTMLElement>(id:string)=>document.getElementById(id) as T
const icon=(key:string)=>`<svg aria-hidden="true"><use href="#${key}"/></svg>`
const esc=(s:string)=>s.replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;').replaceAll("'","&#39;")
const brand=(site:string)=>`<span class="brand ${site}" aria-hidden="true">${sites[site][1]}</span>`
const button=(action:string,text:string,id=0,site='',cls='plain')=>`<button class="${cls}" data-act="${action}" data-id="${id}" data-site="${site}">${text}</button>`
function time(ts:number){
  if(!ts)return '尚未检查'
  const date=new Date(ts*1000)
  const clock=date.toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit',hour12:false})
  if(date.toDateString()===new Date().toDateString())return '今天 '+clock
  return date.toLocaleDateString('zh-CN',{month:'2-digit',day:'2-digit'})+' '+clock
}
const now=()=>Math.floor(Date.now()/1000)
const editor=$<HTMLDialogElement>('editor'),login=$<HTMLDialogElement>('login'),options=$<HTMLDialogElement>('options')
const query=$<HTMLInputElement>('query'),form=$<HTMLFormElement>('item')
type View = 'items' | 'events' | 'accounts'
let state:State, view:View='items', filter='all', editing=0, serial=0, toastID=0, working=false, showing=0
const narrow = matchMedia('(max-width: 760px)')
const sections = [
  ['all','全部商品','bag'], ['available','有货','yes'], ['soldout','缺货','no'],
  ['attention','待确认','question'], ['paused','已暂停','pause']
]
let lastRead=Number(localStorage.getItem('lastRead')||0)
function toast(text:string) {
  const el=$('toast'); el.innerText=text;el.hidden=false
  clearTimeout(toastID);toastID=window.setTimeout(()=>el.hidden=true,3600)
}
function error(text:string) {
  const box=document.querySelector<HTMLElement>('dialog[open] .error')
  if(box) box.innerText=text
  else toast(text)
}
function status(w:Item) {
  const ac=state.Accounts[w.Site].Status
  return w.Paused?'paused':ac==='ready'?w.Status:ac
}

// Keep active controls in the document during background polling.
function update(id:string, html:string) {
  const el=$(id)
  const active=document.activeElement
  const key=active instanceof HTMLElement && el.contains(active) ? active.dataset.focus : undefined
  if (html===previous.get(el)) return
  previous.set(el,html)
  el.innerHTML=html
  if (key) el.querySelector<HTMLElement>(`[data-focus="${CSS.escape(key)}"]`)?.focus({preventScroll:true})
}
const previous=new WeakMap<HTMLElement,string>()
function belongs(w:Item, key:string) {
  const s=status(w)
  if(key==='attention') return !['paused','available','soldout'].includes(s)
  return key==='all'||s===key
}
function drawFilters() {
  const counts=sections.map(([key])=>state.Watches.filter(w=>belongs(w,key)).length)
  const groups=sections.map(([key,label,symbol],i)=>{
    const active=view==='items' && filter===key
    const props=`data-act="filter" data-site="${key}" data-focus="${key}" aria-pressed="${active}"`
    return {
      full:`<button ${props}>${icon(symbol)}${label}<span class="count">${counts[i]}</span></button>`,
      short:`<button ${props}>${key==='all'?'全部':label}</button>`
    }
  })
  update('filters',groups.map(g=>g.full).join(''))
  update('compactFilters',groups.map(g=>g.short).join(''))
  $('compactFilters').hidden=view!=='items'||!state.Watches.length
  document.querySelectorAll<HTMLButtonElement>('[data-view]').forEach(b=>{
    if (b.dataset.view===view) b.setAttribute('aria-current','page')
    else b.removeAttribute('aria-current')
  })
}
function empty(symbol:string, title:string, action='') {
  return `<div class="empty">${icon(symbol)}<h2>${title}</h2>${action}</div>`
}
function productRow(w:Item) {
  const s=status(w)
  const label=esc(w.Name)
  const platform=sites[w.Site][0]
  const info=[w.Spec,w.Area].filter(Boolean).join(' · ')
  const detail=state.Accounts[w.Site].Status==='ready' && !w.Paused ? w.Detail || titles[s] : titles[s]
  return `<div class="item">
    <div class="product"><a href="${esc(w.URL)}" data-focus="link${w.ID}" target="_blank" rel="noreferrer">${label}${icon('arrow')}</a>
      <small data-platform="${platform}">${esc(info)}</small></div>
    <span class="platform">${brand(w.Site)}${platform}</span>
    <span title="${esc(detail)}" class="tag ${s}">${titles[s]}</span>
    <time>${time(w.Checked)}</time>
    <span class="interval">${w.Minutes} 分钟</span>
    <button class="more" data-act="more" data-focus="more${w.ID}" data-id="${w.ID}" aria-label="管理 ${label}">${icon('more')}</button>
  </div>`
}
function paintList(){
  if(!state)return
  drawFilters()
  const welcome=view==='items'&&!state.Watches.length
  $('title').textContent=view==='events'?'提醒记录':sections.find(([k])=>k===filter)![1]
  $('rows').setAttribute('aria-busy','false')
  $('welcome').hidden=!welcome
  $('rows').hidden=welcome
  $('search').hidden=welcome||view!=='items'
  $('new').hidden=view!=='items'
  const slot=$(welcome?'welcome':'addSlot')
  if ($('new').parentElement!==slot)slot.append($('new'))
  if(welcome){update('rows','');return}
  if(view==='events'){
    update('rows',state.Events.map(n=>`<div class="event">${brand(n.Site)}<div>
      <a href="${esc(n.Link)}" data-focus="event${n.ID}" target="_blank" rel="noreferrer">${esc(n.Text)} ${icon('arrow')}</a>
      <small>${time(n.At)} · ${n.Delivery}</small></div></div>`).join('') || empty('bell','暂无提醒记录'))
    return
  }
  const q=query.value.trim().toLowerCase()
  const shown=state.Watches.filter(w=>belongs(w,filter)&&[w.Name,w.Spec,w.Area,sites[w.Site][0]].join(' ').toLowerCase().includes(q))
  if(!shown.length){
    update('rows',empty('searchIcon',q?'没有匹配的商品':'此分类下暂无商品',button('clear','查看全部商品')))
    return
  }
  const header=`<div class="item cols"><span>商品名称</span><span>平台</span><span>库存状态</span><span>最近检查</span><span class="interval">检查间隔</span></div>`
  update('rows',header+shown.map(productRow).join(''))
}
function paint(){
  const list=Object.entries(sites).map(([code,[name]])=>{
    const s=state.Accounts[code].Status
    const label=s==='verify'?'去验证':s==='ready'?'管理':'登录'
    return `<button class="account ${s}" data-act="${s==='ready'?'manage':'open'}" data-site="${code}" data-focus="account${code}" aria-label="${name}，${label}">
      ${brand(code)}<span>${name}</span><span class="account-action">${label}</span></button>`
  })
  update('accounts',list.join(''))
  $('accountAttention').hidden=!Object.values(state.Accounts).some(a=>a.Status==='verify')
  $('health').className='online'
  $('health').textContent=state.Manual?'人工操作中':state.Busy?'正在检查':'服务在线'
  const newest=state.Events[0]?.ID||0
  if (view==='events' && newest>lastRead){
    lastRead=newest
    localStorage.setItem('lastRead',String(lastRead))
  }
  const unread=state.Events.filter(n=>n.ID>lastRead).length
  for(const id of ['unread','mobileUnread']) $(id).textContent=unread?String(unread):''
  $('banner').hidden=!state.Manual
  if(state.Manual){
    $('banner').textContent='浏览器已暂停自动检查，等待完成登录。'
    if(state.CanControl){
      const remain=Math.max(0,state.Manual.Until-now())
      $('timer').innerText=`${Math.floor(remain/60)}:${String(remain%60).padStart(2,'0')}`
      if(showing!==state.Manual.Until){
        showing=state.Manual.Until
        const target=state.Watches.find(w=>w.ID===state.Manual?.Target)
        $('loginTitle').innerText=sites[state.Manual.Site][0]+' · '+(target?target.Spec:'官方页面')
        $('preview').hidden=!target
        $('match').hidden=true
        $('screen').innerHTML='<iframe title="平台登录窗口" src="/remote/vnc.html?autoconnect=true&amp;resize=scale&amp;path=..%2Fremote%2Fwebsockify"></iframe>'
        login.querySelector('.error')!.textContent=''
        login.showModal()
      }
    }
  }
  if(!state.Manual||!state.CanControl) {
    if(login.open) login.close()
    showing=0;$('screen').replaceChildren()
  }
  paintList()
}
async function refresh(){
  const id=++serial
  try{
    const r=await fetch('/api')
    if(!r.ok)throw Error()
    const data=await r.json()
    if(serial!==id)return
    state=data;paint()
  }catch{
    if(serial===id){
      $('health').className='offline'
      $('health').innerText='连接中断'
      $('banner').hidden=false
      $('banner').textContent='连接中断，正在重试…'
      $('rows').setAttribute('aria-busy','false')
    }
  }
}
async function act(Action:string,other:object={},msg=''){
  if(working)return
  working=true; document.body.setAttribute('aria-busy','true')
  const live=document.querySelector('dialog[open] .error')
  if(live)live.textContent=''
  if(Action==='open'){
    if(live)live.textContent='正在打开官方页面…'
    else toast('正在打开官方页面…')
  }
  try{
    const r=await fetch('/api',{method:'POST',headers:{'Content-Type':'application/json','X-StockWatch':'1'},body:JSON.stringify({Action,...other})})
    const data=await r.json()
    if(!r.ok)throw Error(data.error||'请求失败')
    if(Action==='preview'){
      $('match').innerText=(titles[data.Status]||'待确认')+' · '+data.Detail
      $('match').hidden=false
      return
    }
    editor.close();options.close()
    if(Action==='save' && !editing){filter='all';query.value='';switchPage('items')}
    await refresh()
    if(msg)toast(msg)
    else $('toast').hidden=true
  }catch(e){error(e instanceof Error?e.message:'连接失败，请稍后再试')}
  finally{working=false;document.body.removeAttribute('aria-busy')}
}
function edit(w?:Item){
  options.close();form.reset();editing=w?.ID||0
  $('itemTitle').innerText=w?'编辑商品':'添加商品'
  $('remove').hidden=!w
  editor.querySelector('.error')!.textContent=''
  if(w)for(const key of ['Name','URL','Spec','Area','Minutes'] as const){
    (form.elements.namedItem(key) as HTMLInputElement).value=String(w[key])
  }
  editor.showModal()
}
function show(name:string,markup:string){
  $('optionTitle').innerText=name;$('detail').innerHTML=markup
  options.querySelector('.error')!.textContent=''
  if(!options.open)options.showModal()
}
function switchPage(next:View){
  view=next
  document.body.dataset.view=view
  if(state)paint()
  window.scrollTo({top:0,behavior:'instant'})
}
function setFilter(key:string){
  filter=key
  switchPage('items')
}
narrow.addEventListener('change',()=>{
  if (!narrow.matches && view==='accounts') switchPage('items')
  if (narrow.matches) collapse(false)
})
function collapse(yes:boolean){
  document.body.classList.toggle('collapsed',yes)
  $('toggle').setAttribute('aria-expanded',String(!yes))
  $('toggle').title=yes?'显示侧栏':'收起侧栏'
}
$('toggle').onclick=()=>collapse(!document.body.classList.contains('collapsed'))
document.addEventListener('keydown',e=>{
  if(document.querySelector('dialog[open]')||working||!state)return
  if ((e.ctrlKey||e.metaKey)&&e.key.toLowerCase()==='k'&&view==='items'&&!$('search').hidden){
    e.preventDefault();query.focus();query.select()
  }
})
$('new').onclick=()=>edit()
query.oninput=paintList
form.onsubmit=e=>{
  e.preventDefault()
  const data=Object.fromEntries(new FormData(form))
  void act('save',{...data,ID:editing,Minutes:Number(data.Minutes)},'已保存，账号确认后自动检查')
}
$('remove').onclick=()=>{if(confirm('移除此商品的监控？'))void act('remove',{ID:editing},'已移除')}
login.oncancel=e=>{e.preventDefault();void act('cancel')}
document.addEventListener('click',e=>{
  const nav=(e.target as Element).closest<HTMLButtonElement>('button[data-view]')
  if(nav&&!working){switchPage(nav.dataset.view as View);return}
  const b=(e.target as Element).closest<HTMLButtonElement>('button[data-act]')
  if(!b||working||!state)return
  const action=b.dataset.act!,ID=Number(b.dataset.id)||0,Site=b.dataset.site||''
  const item=state?.Watches.find(w=>w.ID===ID)
  switch(action){
    case 'filter':setFilter(Site);break
    case 'clear':filter='all';query.value='';paintList();break
    case 'prefs':
      show('通知设置',`<div class="settings-list">
        <div><span>站内记录</span><span class="enabled">${icon('tick')} 已开启</span></div>
        <div><span>微信推送</span>${state.Push?button('test','发送测试'):button('setup','去配置')}</div></div>`);break
    case 'close':b.closest('dialog')?.close();break
    case 'edit':edit(item);break
    case 'setup':show('微信推送','<p>在部署目录的 .env 文件填写 PUSHPLUS_TOKEN，重新创建 app 容器后，点击「发送测试」。</p><a href="https://www.pushplus.plus/" target="_blank" rel="noreferrer">前往 PushPlus 获取令牌 ↗</a>');break
    case 'test':void act('test',{},'测试推送已受理');break
    case 'manage':
      show(sites[Site][0],`<p>更换账号或退出登录，请在平台官方页面操作。停用检查会保留浏览器登录状态。</p><div class="actions">${button('disable','停用检查',0,Site)}${button('open','打开平台',0,Site,'primary')}</div>`);break
    case 'more':
      if(item){
        const s=status(item)
        const message=s==='pending'?'请先登录该平台':s==='verify'?'请先完成验证':item.Detail||titles[s]
        show(item.Name,`<p>${esc(item.Spec)} · ${esc(message)}</p>
          <small>最近检查　${time(item.Checked)}${item.LastKnown?'　上次确认'+titles[item.LastKnown]:''}</small>
          <div class="actions">${button('edit','编辑',ID)}${button(item.Paused?'resume':'pause',item.Paused?'恢复':'暂停',ID)}
            ${!item.Paused&&state.Accounts[item.Site].Status==='ready'?button('check','检查',ID):''}
            ${button('open',s==='verify'?'去验证':'校对商品',ID,item.Site,'primary')}</div>`)
      }break
    case 'open':void act('open',{Site,ID});break
    case 'preview':case 'confirm':case 'cancel':void act(action);break
    default:void act(action,{ID,Site},action==='check'?'已加入检查队列':'已更新')
  }
})
void refresh()
window.setInterval(()=>{if(!working)void refresh()},3500)
