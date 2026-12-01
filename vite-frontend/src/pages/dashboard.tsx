import { AdminOverview } from "@/pages/dashboard/admin-overview";
import { UserOverview } from "@/pages/dashboard/user-overview";
import { isAdmin } from "@/utils/auth";

/** Overview page: admin infrastructure health or user package dashboard. */
export default function DashboardPage() {
  return isAdmin() ? <AdminOverview /> : <UserOverview />;
}
