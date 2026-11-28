import { createRouter, createWebHistory } from "vue-router";
import ProjectEnvironment from "./pages/ProjectEnvironment.vue";

export const navigation = [
  { path: "/experiments", label: "故障实验", component: () => import("./pages/FaultExperiments.vue") },
  { path: "/load-tests", label: "全链路压测", component: () => import("./pages/LoadTests.vue") },
  { path: "/simulation", label: "仿真造数", component: () => import("./pages/DataSimulation.vue") },
  { path: "/traffic-recording", label: "流量录制", component: () => import("./pages/TrafficRecording.vue") },
  { path: "/environments", label: "项目环境", component: ProjectEnvironment },
];

export const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes: [
    { path: "/", redirect: "/experiments" },
    ...navigation.map(({ path, component }) => ({ path, component })),
    { path: "/:pathMatch(.*)*", component: () => import("./pages/NotFound.vue") },
  ],
});
