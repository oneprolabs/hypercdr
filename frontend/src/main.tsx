import React from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import type { HyperCDRFrontendModule } from "./app/extensions";
import { Building2, Users, KeyRound, Globe, Shield } from 'lucide-react';
import CommunityMigrationAuthorizationsPage from './features/migrations/community-migration-authorizations-page';
import "./styles.css";
import { PublicAuthPage, SaaSLoginSupplement } from './features/saas/saas-auth';
import { PersonalInformation, OrganizationInformation } from './features/saas/organization-settings';
import { AccountAccess } from './features/saas/account-access';
import { AccessLoginPage } from './features/saas/access-login-page';
import { PlatformDirectory } from './features/saas/platform-directory';
import { MembersPage } from './features/saas/members-page';
import { RolesPage } from './features/saas/roles-page';
import { SubscriptionPage } from './features/saas/subscription-page';

import { VerifyBoundEmail } from './features/saas/bound-email';

const modules:HyperCDRFrontendModule[]=[
{id:'roles',view:'extension:roles',navigation:{label:'Roles & Permissions',description:'Organization business roles and permissions',icon:Shield,order:45,group:'settings'},component:RolesPage,isVisible:({currentUser})=>currentUser.role==='admin'||currentUser.systemAdmin===true},
{id:'license',view:'extension:license',navigation:{label:'Subscription',description:'Organization plan, cluster capacity and billing',icon:KeyRound,order:50,group:'settings'},component:SubscriptionPage,isVisible:({currentUser})=>currentUser.role==='admin'||currentUser.systemAdmin===true},
{id:'platform-users',view:'extension:platform-users',navigation:{label:'Users',description:'All platform users and organization ownership',icon:Users,order:60,group:'settings'},component:props=><PlatformDirectory {...props} kind="users"/>,isVisible:({currentUser})=>currentUser.systemAdmin===true},
{id:'platform-organizations',view:'extension:platform-organizations',navigation:{label:'Organizations',description:'All organizations and their members',icon:Building2,order:70,group:'settings'},component:props=><PlatformDirectory {...props} kind="organizations"/>,isVisible:({currentUser})=>currentUser.systemAdmin===true},
{id:'platform-access',view:'extension:platform-access',navigation:{label:'Access & Sign-in',description:'Platform access address and sign-in links',icon:Globe,order:100,group:'settings'},component:AccessLoginPage,isVisible:({currentUser})=>currentUser.systemAdmin===true},
{id:'signin-security',view:'extension:signin-security',navigation:{label:'Sign-in & Security',description:'Password and Google sign-in',icon:KeyRound,order:20,group:'settings'},component:AccountAccess},
{id:'organization',view:'extension:organization',navigation:{label:'Organization',description:'Your organization information',icon:Building2,order:30,group:'settings'},component:OrganizationInformation,isVisible:({currentUser})=>!currentUser.systemAdmin},
{id:'members',view:'extension:members',navigation:{label:'Members',description:'Organization members and invitations',icon:Users,order:40,group:'settings'},component:MembersPage,isVisible:({currentUser})=>!currentUser.systemAdmin},{id:'community-migration',view:'extension:community-migration',navigation:{label:'Upgrade to Enterprise',description:'Authorize and monitor Community migration',icon:Building2,order:130,group:'settings'},component:({toast})=><CommunityMigrationAuthorizationsPage toast={toast}/>,isVisible:()=>false /* Temporarily hide the Enterprise upgrade entry. */}];
async function start() {
  const styles = [...document.querySelectorAll<HTMLLinkElement>('link[data-hcdr-boot-styles]')];
  await Promise.all(styles.map(async link => {
    if (link.dataset.hcdrStylesFailed) throw new Error('Console styles failed to load');
    if (!link.sheet) {
      await new Promise<void>((resolve, reject) => {
        link.addEventListener('load', () => resolve(), { once: true });
        link.addEventListener('error', () => reject(new Error('Console styles failed to load')), { once: true });
      });
    }
    link.media = 'all';
  }));
  createRoot(document.getElementById("root") as HTMLElement).render(
    <React.StrictMode>
      {window.location.pathname==='/verify-email'?<VerifyBoundEmail/>:['/signup','/join','/auth/complete'].includes(window.location.pathname)?<PublicAuthPage/>:<App modules={modules} profileComponent={PersonalInformation} profileLabel="Personal Information" loginSupplement={<SaaSLoginSupplement/>}/>}
    </React.StrictMode>
  );
}

void start().catch(() => {
  const status = document.querySelector('.hcdr-boot-status');
  if (status) status.textContent = 'Could not load the console. Refresh to retry.';
});
