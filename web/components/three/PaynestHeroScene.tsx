"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { Canvas, useFrame } from "@react-three/fiber";
import { Float, Line, RoundedBox, Sparkles } from "@react-three/drei";
import { EffectComposer, Bloom } from "@react-three/postprocessing";
import * as THREE from "three";

function NetworkCore({ pointerScale = 1 }: { pointerScale?: number }) {
  const rootRef = useRef<THREE.Group>(null);
  const ringARef = useRef<THREE.Mesh>(null);
  const ringBRef = useRef<THREE.Mesh>(null);
  const innerRef = useRef<THREE.Mesh>(null);

  const pathPoints = useMemo(() => {
    const curves: [number, number, number][][] = [
      [
        [-2.1, 0.7, 0.4],
        [-0.7, 1.1, 0.9],
        [0, 0, 0],
        [1.1, -0.8, 0.7],
        [2.2, -0.3, -0.2],
      ],
      [
        [-1.8, -1.1, -0.4],
        [-0.6, -0.4, 0.8],
        [0, 0, 0],
        [0.9, 1.0, 0.5],
        [2.0, 0.8, -0.5],
      ],
    ];
    return curves;
  }, []);

  useFrame((state, delta) => {
    if (!rootRef.current) return;
    const t = state.clock.elapsedTime;
    rootRef.current.rotation.y = THREE.MathUtils.lerp(
      rootRef.current.rotation.y,
      state.pointer.x * 0.28 * pointerScale + Math.sin(t * 0.25) * 0.14,
      Math.min(1, delta * 3.5),
    );
    rootRef.current.rotation.x = THREE.MathUtils.lerp(
      rootRef.current.rotation.x,
      -state.pointer.y * 0.18 * pointerScale,
      Math.min(1, delta * 3.5),
    );
    if (ringARef.current) ringARef.current.rotation.z += delta * 0.24;
    if (ringBRef.current) ringBRef.current.rotation.y -= delta * 0.2;
    if (innerRef.current) {
      innerRef.current.rotation.y += delta * 0.35;
      innerRef.current.rotation.x += delta * 0.15;
    }
  });

  return (
    <group ref={rootRef}>
      {/* Central luminous geometric settlement core */}
      <Float speed={1.6} rotationIntensity={0.25} floatIntensity={0.35}>
        <mesh ref={innerRef}>
          <icosahedronGeometry args={[0.92, 1]} />
          <meshStandardMaterial
            color="#1B3C7A"
            emissive="#4F8CFF"
            emissiveIntensity={0.95}
            metalness={0.75}
            roughness={0.2}
            wireframe={false}
          />
        </mesh>
        <mesh scale={1.18}>
          <icosahedronGeometry args={[0.92, 1]} />
          <meshBasicMaterial color="#43D9F5" wireframe transparent opacity={0.35} />
        </mesh>
      </Float>

      {/* Orbital payment clearing rings */}
      <mesh ref={ringARef} rotation={[Math.PI / 2.6, 0.3, 0]}>
        <torusGeometry args={[1.95, 0.025, 24, 96]} />
        <meshStandardMaterial color="#4F8CFF" emissive="#4F8CFF" emissiveIntensity={1.6} />
      </mesh>
      <mesh ref={ringBRef} rotation={[-Math.PI / 3, -0.45, 0.3]}>
        <torusGeometry args={[2.35, 0.02, 20, 96]} />
        <meshStandardMaterial color="#815BFF" emissive="#815BFF" emissiveIntensity={1.4} />
      </mesh>

      {/* Connected glowing network arcs */}
      {pathPoints.map((pts, i) => (
        <Line
          key={i}
          points={pts}
          color={i === 0 ? "#43D9F5" : "#815BFF"}
          lineWidth={1.4}
          transparent
          opacity={0.7}
        />
      ))}

      {/* Translucent floating payment instrument cards */}
      <Float speed={2} rotationIntensity={0.2} floatIntensity={0.55}>
        <group position={[-1.95, 0.85, 0.65]} rotation={[0.18, 0.42, -0.14]}>
          <RoundedBox args={[1.28, 0.78, 0.06]} radius={0.07} smoothness={4}>
            <meshPhysicalMaterial
              color="#172A54"
              emissive="#4F8CFF"
              emissiveIntensity={0.25}
              roughness={0.2}
              metalness={0.55}
              transparent
              opacity={0.88}
            />
          </RoundedBox>
          <mesh position={[-0.36, 0.14, 0.04]}>
            <boxGeometry args={[0.24, 0.16, 0.02]} />
            <meshStandardMaterial color="#43D9F5" emissive="#43D9F5" emissiveIntensity={1.4} />
          </mesh>
        </group>
      </Float>

      <Float speed={1.7} rotationIntensity={0.25} floatIntensity={0.45}>
        <group position={[1.95, -0.75, 0.75]} rotation={[-0.16, -0.46, 0.16]}>
          <RoundedBox args={[1.22, 0.74, 0.06]} radius={0.07} smoothness={4}>
            <meshPhysicalMaterial
              color="#221C4D"
              emissive="#815BFF"
              emissiveIntensity={0.28}
              roughness={0.22}
              metalness={0.5}
              transparent
              opacity={0.88}
            />
          </RoundedBox>
          <mesh position={[0.32, -0.16, 0.04]}>
            <sphereGeometry args={[0.08, 16, 16]} />
            <meshStandardMaterial color="#35D6A0" emissive="#35D6A0" emissiveIntensity={1.8} />
          </mesh>
        </group>
      </Float>

      <Float speed={1.4} rotationIntensity={0.18} floatIntensity={0.4}>
        <group position={[1.45, 1.35, -0.6]} rotation={[0.24, -0.3, -0.12]}>
          <RoundedBox args={[0.96, 0.6, 0.05]} radius={0.06} smoothness={4}>
            <meshPhysicalMaterial
              color="#10253F"
              emissive="#43D9F5"
              emissiveIntensity={0.2}
              roughness={0.25}
              metalness={0.45}
              transparent
              opacity={0.8}
            />
          </RoundedBox>
        </group>
      </Float>

      {/* Orbital node satellites */}
      {[
        [-1.95, 0.85, 0.65],
        [1.95, -0.75, 0.75],
        [1.45, 1.35, -0.6],
        [-1.55, -1.25, -0.3],
      ].map((pos, idx) => (
        <mesh key={idx} position={pos as [number, number, number]}>
          <sphereGeometry args={[0.065, 16, 16]} />
          <meshStandardMaterial
            color={idx % 2 === 0 ? "#43D9F5" : "#4F8CFF"}
            emissive={idx % 2 === 0 ? "#43D9F5" : "#815BFF"}
            emissiveIntensity={2}
          />
        </mesh>
      ))}
    </group>
  );
}

export function PaynestHeroFallback() {
  return (
    <div className="relative flex h-[380px] w-full items-center justify-center overflow-hidden rounded-3xl border border-slate-400/15 bg-gradient-to-br from-[#121D3A] via-[#0B1226] to-[#070B18] sm:h-[460px]">
      <div className="pointer-events-none absolute h-72 w-72 rounded-full bg-[#4F8CFF]/20 blur-3xl" />
      <div className="pointer-events-none absolute -bottom-10 right-8 h-56 w-56 rounded-full bg-[#815BFF]/20 blur-3xl" />
      <svg viewBox="0 0 360 300" className="relative z-10 h-72 w-80" aria-hidden="true">
        <defs>
          <linearGradient id="hero-fb-ring" x1="0" y1="0" x2="1" y2="1">
            <stop offset="0%" stopColor="#43D9F5" />
            <stop offset="50%" stopColor="#4F8CFF" />
            <stop offset="100%" stopColor="#815BFF" />
          </linearGradient>
        </defs>
        <ellipse cx="180" cy="150" rx="130" ry="52" transform="rotate(-18 180 150)" fill="none" stroke="url(#hero-fb-ring)" strokeWidth="2" opacity="0.65" />
        <ellipse cx="180" cy="150" rx="110" ry="44" transform="rotate(24 180 150)" fill="none" stroke="#815BFF" strokeWidth="1.6" opacity="0.55" />
        <polygon points="180,90 228,125 212,185 148,185 132,125" fill="#172A54" stroke="#43D9F5" strokeWidth="2" opacity="0.92" />
        <rect x="40" y="76" width="96" height="58" rx="10" fill="#142347" stroke="rgba(79,140,255,0.5)" />
        <rect x="226" y="168" width="96" height="58" rx="10" fill="#1D1947" stroke="rgba(129,91,255,0.5)" />
        <circle cx="136" cy="105" r="5" fill="#43D9F5" />
        <circle cx="226" cy="195" r="5" fill="#35D6A0" />
      </svg>
    </div>
  );
}

export function PaynestHeroCanvas() {
  const containerRef = useRef<HTMLDivElement>(null);
  const [inView, setInView] = useState(true);
  const [canWebGL, setCanWebGL] = useState(true);
  const [reducedMotion, setReducedMotion] = useState(false);
  const [isMobile, setIsMobile] = useState(false);

  useEffect(() => {
    const mq = window.matchMedia("(prefers-reduced-motion: reduce)");
    setReducedMotion(mq.matches);
    const mobileMq = window.matchMedia("(max-width: 768px)");
    setIsMobile(mobileMq.matches);

    try {
      const canvas = document.createElement("canvas");
      const gl = canvas.getContext("webgl") || canvas.getContext("experimental-webgl");
      if (!gl) setCanWebGL(false);
    } catch {
      setCanWebGL(false);
    }

    const node = containerRef.current;
    if (!node || typeof IntersectionObserver === "undefined") return;
    const obs = new IntersectionObserver(
      (entries) => {
        setInView(entries[0]?.isIntersecting ?? true);
      },
      { threshold: 0.05 },
    );
    obs.observe(node);
    return () => obs.disconnect();
  }, []);

  if (!canWebGL || reducedMotion) {
    return (
      <div ref={containerRef}>
        <PaynestHeroFallback />
      </div>
    );
  }

  return (
    <div
      ref={containerRef}
      className="relative h-[380px] w-full overflow-hidden rounded-3xl border border-slate-400/[0.15] bg-gradient-to-br from-[#0F1832]/90 via-[#090F22] to-[#070B18] shadow-[0_30px_90px_-30px_rgba(79,140,255,0.45)] sm:h-[460px]"
    >
      <div
        className="pointer-events-none absolute -top-24 right-10 h-64 w-64 rounded-full bg-[#4F8CFF]/20 blur-3xl"
        aria-hidden="true"
      />
      <div
        className="pointer-events-none absolute -bottom-24 left-6 h-64 w-64 rounded-full bg-[#815BFF]/20 blur-3xl"
        aria-hidden="true"
      />

      <Canvas
        dpr={isMobile ? [1, 1.25] : [1, 1.75]}
        camera={{ position: [0, 0.25, 6.2], fov: 42 }}
        frameloop={inView ? "always" : "demand"}
        gl={{ antialias: true, powerPreference: "high-performance", alpha: true }}
      >
        <ambientLight intensity={0.65} />
        <directionalLight position={[5, 6, 4]} intensity={1.8} color="#9CC2FF" />
        <pointLight position={[-4, -2, 3]} intensity={1.5} color="#815BFF" />
        <pointLight position={[3, 2, 4]} intensity={1.4} color="#43D9F5" />

        <NetworkCore pointerScale={isMobile ? 0.35 : 1} />
        <Sparkles
          count={isMobile ? 20 : 48}
          scale={5.5}
          size={1.6}
          speed={0.25}
          color="#7CE7FA"
          opacity={0.45}
        />

        {!isMobile && (
          <EffectComposer>
            <Bloom luminanceThreshold={0.75} mipmapBlur intensity={0.45} />
          </EffectComposer>
        )}
      </Canvas>
    </div>
  );
}
