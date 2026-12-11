import { NavLink, Outlet, useNavigation } from 'react-router';
import { useLinkTo } from '../lib/urlState.ts';
import { AsOfBanner, AsOfPicker } from './AsOfPicker.tsx';

/** App shell: header with navigation and the global as-of control. */
export function Layout() {
  const linkTo = useLinkTo();
  const navigation = useNavigation();
  const navCls = ({ isActive }: { isActive: boolean }) =>
    `rounded px-2 py-1 text-[13px] ${isActive ? 'bg-white/12 text-white' : 'text-white/75 hover:text-white'}`;

  return (
    <div className="min-h-screen">
      <header className="bg-ink text-white">
        <div className="mx-auto flex h-12 max-w-[1320px] items-center gap-6 px-6">
          <NavLink
            to={linkTo('/')}
            className="flex items-center gap-2 font-semibold tracking-tight"
          >
            <svg aria-hidden width="18" height="18" viewBox="0 0 18 18" className="shrink-0">
              <rect x="1" y="9" width="3" height="8" fill="#5fb98a" />
              <rect x="5.5" y="5" width="3" height="12" fill="#5fb98a" />
              <rect x="10" y="2" width="3" height="15" fill="#e0a640" />
              <rect x="14.5" y="11" width="2.5" height="6" fill="#e0675d" />
            </svg>
            SLO Manager
          </NavLink>
          <nav aria-label="Main" className="flex items-center gap-1">
            <NavLink to={linkTo('/')} end className={navCls}>
              SLOs
            </NavLink>
            <NavLink to={linkTo('/slos/new')} className={navCls}>
              Create SLO
            </NavLink>
          </nav>
          <div className="ml-auto">
            <AsOfPicker />
          </div>
        </div>
      </header>
      <AsOfBanner />
      <main
        className={`mx-auto max-w-[1320px] px-6 py-5 ${navigation.state === 'loading' ? 'opacity-70' : ''}`}
      >
        <Outlet />
      </main>
    </div>
  );
}
