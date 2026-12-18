import { Navigate, NavLink, Outlet, Route, Routes } from 'react-router-dom'
import { ClockBar } from './components/ClockBar'
import { Attention } from './pages/admin/Attention'
import { Outbox } from './pages/admin/Outbox'
import { Pipeline } from './pages/admin/Pipeline'
import { QuizEditor } from './pages/admin/QuizEditor'
import { Settings } from './pages/admin/Settings'
import { StudentDetail } from './pages/admin/StudentDetail'
import { ParentForm } from './pages/ParentForm'
import { StudentApp } from './pages/StudentApp'

function AdminLayout() {
  return (
    <div className="admin">
      <header>
        <h1>Alcovia Admin</h1>
        <nav>
          <NavLink to="/admin" end>Pipeline</NavLink>
          <NavLink to="/admin/attention">Needs attention</NavLink>
          <NavLink to="/admin/outbox">Outbox</NavLink>
          <NavLink to="/admin/quiz">Onboarding quiz</NavLink>
          <NavLink to="/admin/settings">Settings</NavLink>
        </nav>
      </header>
      <ClockBar />
      <main>
        <Outlet />
      </main>
    </div>
  )
}

export default function App() {
  return (
    <Routes>
      {/* Admin panel */}
      <Route path="/admin" element={<AdminLayout />}>
        <Route index element={<Pipeline />} />
        <Route path="students/:id" element={<StudentDetail />} />
        <Route path="attention" element={<Attention />} />
        <Route path="outbox" element={<Outbox />} />
        <Route path="quiz" element={<QuizEditor />} />
        <Route path="settings" element={<Settings />} />
      </Route>

      {/* Parent-facing onboarding form (link sent by SMS/WhatsApp/email) */}
      <Route path="/onboard/:token" element={<ParentForm />} />

      {/* Mock student app: login + adaptive onboarding quiz */}
      <Route path="/app" element={<StudentApp />} />

      <Route path="*" element={<Navigate to="/admin" replace />} />
    </Routes>
  )
}
