import { useEffect, type ReactElement } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router-dom";
import Layout from "@/components/Layout";
import { AuthProvider, useAuth, type Permission } from "@/contexts/AuthContext";
import Cluster from "@/pages/Cluster";
import ClusterJoin from "@/pages/ClusterJoin";
import Dashboard from "@/pages/Dashboard";
import Diameter from "@/pages/Diameter";
import Emergency from "@/pages/Emergency";
import Initialize from "@/pages/Initialize";
import Login from "@/pages/Login";
import Messages from "@/pages/Messages";
import Operator from "@/pages/Operator";
import Profile from "@/pages/Profile";
import SingleSignOn from "@/pages/SingleSignOn";
import SMPP from "@/pages/SMPP";
import UserDetail from "@/pages/UserDetail";
import Users from "@/pages/Users";
import { forgetReturnPath, returnPath } from "@/utils/returnPath";

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route path="/initialize" element={<Initialize />} />
      <Route path="/initialize/join" element={<ClusterJoin />} />
      <Route
        path="*"
        element={
          <AuthProvider>
            <Layout>
              <Pages />
            </Layout>
          </AuthProvider>
        }
      />
    </Routes>
  );
}

const pages: { path: string; element: ReactElement; permission: Permission }[] =
  [
    { path: "/dashboard", element: <Dashboard />, permission: "diameter:read" },
    { path: "/operator", element: <Operator />, permission: "operator:read" },
    { path: "/diameter", element: <Diameter />, permission: "diameter:read" },
    { path: "/smpp", element: <SMPP />, permission: "esme:read" },
    {
      path: "/emergency",
      element: <Emergency />,
      permission: "emergency:read",
    },
    { path: "/messages", element: <Messages />, permission: "message:read" },
    { path: "/users", element: <Users />, permission: "user:admin" },
    {
      path: "/single-sign-on",
      element: <SingleSignOn />,
      permission: "oidc:read",
    },
    { path: "/cluster", element: <Cluster />, permission: "cluster:read" },
    {
      path: "/users/:email",
      element: <UserDetail />,
      permission: "user:admin",
    },
  ];

function Pages() {
  const auth = useAuth();
  const home = auth.can("diameter:read")
    ? "/dashboard"
    : auth.can("message:read")
      ? "/messages"
      : "/profile";

  return (
    <Routes>
      {pages
        .filter(({ permission }) => auth.can(permission))
        .map(({ path, element }) => (
          <Route key={path} path={path} element={element} />
        ))}
      <Route path="/profile" element={<Profile />} />
      <Route path="/cores" element={<Navigate to="/diameter" replace />} />
      <Route path="*" element={<Home home={home} />} />
    </Routes>
  );
}

function Home({ home }: { home: string }) {
  const { pathname } = useLocation();
  const target = (pathname === "/" && returnPath()) || home;

  useEffect(() => forgetReturnPath(), []);

  return <Navigate to={target} replace />;
}
