import {it,expect,vi} from 'vitest';
import {render,screen,fireEvent,act} from '@testing-library/react';
import {createElement as h} from 'react';
import BrowserCacheCard from '@/components/BrowserCacheCard';
import type {DomainDetail,CacheControlPreview} from '@/lib/api';
const api=vi.hoisted(()=>({updateDomain:vi.fn(),previewCacheControl:vi.fn()}));vi.mock('@/lib/api',()=>api);
function deferred<T>(){let resolve!:(v:T)=>void;const promise=new Promise<T>(r=>{resolve=r});return {promise,resolve}}
const result=(value:string)=>({value,source:'browser_cache'} as CacheControlPreview);
it('latest probe owns result',async()=>{
 api.previewCacheControl.mockResolvedValueOnce(result('control'));
 render(h(BrowserCacheCard,{host:'a.test',detail:{browser_cache:{}} as DomainDetail,onSaved:()=>{}}));
 const field=screen.getByPlaceholderText('/assets/app.4f2a1c.js');
 fireEvent.keyDown(field,{key:'Enter'});await act(async()=>{});
 expect(screen.getByText('control')).toBeTruthy();
 const old=deferred<CacheControlPreview>(),newer=deferred<CacheControlPreview>();
 api.previewCacheControl.mockReturnValueOnce(old.promise).mockReturnValueOnce(newer.promise);
 fireEvent.change(field,{target:{value:'/old'}});fireEvent.keyDown(field,{key:'Enter'});
 fireEvent.change(field,{target:{value:'/new'}});fireEvent.keyDown(field,{key:'Enter'});
 await act(async()=>{newer.resolve(result('new-result'));await newer.promise});
 expect(screen.getByText('new-result')).toBeTruthy();
 await act(async()=>{old.resolve(result('old-result'));await old.promise});
 const got=screen.queryByText('new-result')!==null;
 expect(got).toBe(true);
});
