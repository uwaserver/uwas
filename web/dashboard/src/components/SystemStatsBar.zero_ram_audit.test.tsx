import {it,expect,vi} from 'vitest';
import {render,screen,act,cleanup} from '@testing-library/react';
import {createElement as h} from 'react';
import SystemStatsBar from '@/components/SystemStatsBar';
const api=vi.hoisted(()=>({fetchSystem:vi.fn()}));vi.mock('@/lib/api',()=>api);
it('RAM0 valid usage',async()=>{
 api.fetchSystem.mockResolvedValue({ram_total_bytes:100,ram_available_bytes:50});
 render(h(SystemStatsBar));await act(async()=>{});expect(screen.getByTitle('RAM usage').textContent).toContain('50%');cleanup();
 api.fetchSystem.mockResolvedValue({ram_total_bytes:100,ram_available_bytes:0});
 render(h(SystemStatsBar));await act(async()=>{});
 const got=screen.getByTitle('RAM usage').textContent;

 expect(got).toContain('100%');
});
