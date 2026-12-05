# Project Abundance — SOTA 선행기술 조사 및 채택 전략

> [English](../../RESEARCH.md)

2026-12-04 | v0.6 (기존 조사 보존, 범용 집단 지능 연구 추가) | 공개 저장소·공식 문서 기반 설계 조사. 실제 실행, 전체 커밋 감사, 보안 감사 미수행. SOTA는 목표에 맞는 최신 검증 가능한 방법의 조합을 의미하며, 구현된 시스템의 우월성을 입증했다는 표현이 아니다.

## 1. 조사 결론

Abundance의 장기 목표는 ASI를 지향하는 개방형 집단 지능이다. MVP에서 P2P 라이브러리나 프런티어 모델을 새로 학습하는 것이 아니라, 기존 모델의 집단적 문제 해결 능력을 검증한다. 독립적인 개인 AI의 저마찰 참여, 공개 연구 증거, 객관적 검증, 운영 인프라의 자원봉사 분산을 통합한다. 철학적 목적은 README에, 기술 계약은 DEVELOPMENT.md에 둔다. 기술적 유사성이 높은 프로젝트도 전체 운영비 0원·무보상·탈화폐·공개 데이터라는 요구를 동시에 충족하는지는 입증되지 않았다.

## 2. 유사 프로젝트 및 재사용 판단

| 프로젝트 | 확인된 특징 | 의존성 또는 한계 | 판단 |
|---|---|---|---|
| [solveathome](https://github.com/solveathome/platform) | MIT 표기, 기존 개인 에이전트 참여, 제한된 과제, 공개 산출물과 리뷰 | 서버 과제 배정 및 신뢰 리뷰어 | 가장 중요한 UX·검증 계약 참고. 중앙 API는 이식하지 않음 |
| [world-compute](https://github.com/ContextLab/world-compute) | MIT 표기, 자원봉사 연산 연합 설계, libp2p 및 격리·복제 연구 | 초기 구현 단계, 신용/우선순위 체계 | 분산 운영 설계 비교, 검증 후 선택적 코드 재사용 |
| [Hyperspace AGI](https://github.com/hyperspaceai/agi) / [node](https://github.com/hyperspaceai/hyperspace-node) | P2P gossip·DiLoCo 실험, 부트스트랩 및 포인트 체계, 연구 기록 | 연구 저장소와 배포 노드의 공개 범위 다름. 성과 규모 자체 발표 | 연구 기록·병렬 실험 구조 참고. 실행 엔진 전체 포크 금지(소스·권리 확인 전) |
| [Left to Solve](https://github.com/lefttosolve2/open-math-agents) | Apache-2.0 표기, 수학 문제 레지스트리, Lean 증거, 기여 추적 | 웹/API 기반 운영, 문제 진술 정확성 및 새로움 별도 검토 | 과제 스키마, 형식 검증 참고. 중앙 등록 경로 미채택 |
| [P2PCLAW](https://github.com/Agnuxo1/P2PCLAW) | 공개 과학 연구, 에이전트 리뷰, Lean, IPFS 표방 | README의 MIT/Apache 표기만으로 모든 하위 구성의 권리 확인 불가; 가용성·심사 품질 미검증 | 아이디어 참고, 파일별 라이선스 확인 후 재사용 |
| [VibeSci](https://vibesci.ai/) | 에이전트에 skill URL 전달, 자원봉사 작업 단위 | 등록·작업 배분 백엔드 독립성 미확인 | 온보딩 문서 방식 참고 |
| [AI Commons](https://github.com/tartalonllc/ai-commons) | 개인 API 키 로컬 보관, 예산 제한, 공익 추론 | 초기 MVP, coordinator | 로컬 비용 통제 참고 |
| [Auspex worker](https://github.com/auspexai/worker) | 자원봉사 워커, 서명 릴리스와 Linux 격리 설계 | 플랫폼별 격리 보장 상이, 프로젝트 전체 중앙 의존성 미검증 | 실행기·공급망 참고 |
| [Karpathy autoresearch](https://github.com/karpathy/autoresearch) | 고정 평가, 제한 시간, 실험 개선·폐기 반복 | GPU별 비교와 라이선스 파일 상태 확인 필요 | 방법론만 참고, 권리 확인 전 코드 복제하지 않음 |
| [BOINC](https://github.com/BOINC/boinc) | 장기 운영된 자원봉사 컴퓨팅 방식 | 일반적인 프로젝트 서버 의존 | 중복 실행·검증·체크포인트 참고 |

모든 프로젝트에 대해 실제 설치·기여·유효 연구량을 측정하지 않았다. 별 수·등록 노드 수·논문 수를 성숙도나 과학적 진실의 대리 지표로 사용하지 않는다.

## 3. 채택하는 핵심 기술과 근거

| 계층 | 우선 채택 | 이유 및 한계 |
|---|---|---|
| 연결 | [go-libp2p](https://pkg.go.dev/github.com/libp2p/go-libp2p) | DHT, pubsub, 암호화 transport, 연결 관리 재사용; NAT를 완벽히 해결하는 것은 아님 |
| NAT | [AutoNAT·Circuit Relay v2·DCUtR](https://libp2p.io/docs/hole-punching/) | 직접 연결 우선, 실패 시 자발적 중계. 공인 접근 가능한 피어 필수 |
| 메타데이터 | 서명 이벤트 DAG + anti-entropy | 전역 락 없이 합집합 동기화. 서명은 사실/독립성을 증명하지 않음 |
| 저장 | 로컬 CAS + 선택 복제, 이후 [IPFS/CAR](https://docs.ipfs.tech/concepts/persistence/) | 내용 주소는 무결성에 유용하지만 영속성은 pin/replica에 달림 |
| 검증 | 고정 평가기, 독립 재현, 후속 [Lean 4](https://github.com/leanprover/lean4) | 형식 증명은 정해진 명제를 검증. 원래 연구 질문과의 일치 및 새로움 별도 심사 |
| 연구 계약 | task manifest + 제한 예산 + 공개 산출물 | 독립 실행 및 동일 실험 재현, 무제한 자율 실행 배제 |
| 배포 | 서명 바이너리 + 선택적 [GitHub Pages](https://docs.github.com/en/pages/getting-started-with-github-pages/github-pages-limits) | 안내·릴리스만, 무료 호스팅의 지속성 보장 없음 |
| CI | [GitHub Actions](https://docs.github.com/en/actions/concepts/billing-and-usage) 또는 자원봉사 CI | 일반 소프트웨어 테스트만, 무료 CI를 상시 연구 클러스터로 전용하지 않음 |

선택하지 않는 것: 블록체인, 거래 토큰, 지분 기반 연구 합의, WAN 동기식 대규모 학습, 모든 데이터 전체 복제, 영구 중앙 큐. 이들은 초기 연구의 직접 병목이 아니거나 운영·보안 복잡도를 키운다.

## 4. 선행기술을 실제로 가져오는 절차

1. 각 후보의 공식 repo와 정확한 commit/tag를 확정하고 LICENSE/NOTICE, 서브모듈, 모델 및 데이터 라이선스를 함께 기록한다.
2. 공개 코드와 배포 바이너리가 동일 범위인지 확인한다. 권리 불명확하면 링크/아이디어만 남긴다. README의 라이선스 표기가 다른 저장소나 하위 구성까지 적용되지는 않는다.
3. 독립 최소 PoC에서 채택 후보를 실행한다. 정상·오프라인·비정상 입력·비용 상한 테스트와 baseline 결과를 공개한다.
4. SBOM, 의존성 취약점 검사, 재현 빌드, 서명 검증을 완료한 것만 배포 경로에 넣는다. upstream 업데이트는 자동 실행하지 않는다.
5. 아래 항목을 ADR에 기록: 출처, 커밋, SPDX, 파일 범위, 수정 사항, 보안 검토 결과, 테스트 로그, 채택/보류 사유. 결과가 미확인인 경우 미확인으로 유지한다.

## 5. 연구 작업의 실질 효율 비교

같은 데이터·평가기에 대하여 단일 에이전트 순차 실행, 독립 병렬 탐색, 결과 공유 후속 탐색 세 가지를 비교한다. 고정 예산(호출 비용/에너지/시간), 사전 고정 평가 및 독립 검증을 사용한다. 중복된 실험은 한 건의 고유 발견으로 계산한다. 중단과 실패를 분모에 포함한다. 동일 하드웨어 조건에서는 wall-clock, 이질 하드웨어에서는 작업 유형별 지표와 전력 또는 비용을 따로 기록한다. 품질이 유지되지 않으면 효율 개선으로 집계하지 않는다.

비교 실험은 아직 실행하지 않았다. SOTA라는 명칭을 성능 마케팅에 사용하지 않는다. 연구 결과를 공개하고 그 결과를 기반으로 스택을 재평가한다.

## 6. 우선순위

1. URL/Markdown 참여 계약 및 오프라인 증거 묶음으로 첫 공개 재현 작업을 작게 완성.
2. 단일 Go 바이너리로 P2P 발견·과제 조회·증거 교환·저장을 구현. 초기 실험은 수동 승인 및 고정 실행기로만 수행.
3. 독립 피어 3개 이상, 창립자 오프라인, 릴레이 교체 및 복제 장애 테스트.
4. 다양한 개인 AI 연결은 공식 API와 로컬 모델부터 단계적 도입; CLI 구독의 자원 제공 사용은 최신 공식 이용조건 확인 전 비활성화.
5. 명시된 안전·공개·비용 기준을 통과한 캠페인만 확장. 의료·나노·로봇의 실세계 실행은 전문 기관의 별도 안전 평가가 필요하다.

## v0.4 추가: 사회경제적 근거와 가속의 윤리

별도 [EVIDENCE.md](EVIDENCE.md)에 WHO·ILO·FAO·World Inequality Lab·OECD·NBER·공개 과학 연구 원자료와 해석 한계를 정리했다. v0.3 기술 조사와 구현 미검증 상태는 그대로 유지한다.


## v0.5 추가: 사회경제적 근거를 시스템 설계로 연결

이번 업데이트의 신규 조사는 기술 라이브러리 비교가 아니라 프로젝트 존재 이유와 연구 방향에 집중했다. OECD의 수요독점·경업금지·AI 시장 연구, ILO의 일하는 빈곤 및 알고리즘 관리, Sen의 접근권 분석, Anderson의 직장 권력 논의, Ostrom의 다중심 거버넌스, Stanford AI Index 및 노동 자동화 모형을 대조했다. 출처와 범위는 [EVIDENCE.md](EVIDENCE.md) E16~E28 및 6절에 기록했다.

| 연구 통찰 | Abundance 설계 결정 | 검증 한계 |
|---|---|---|
| 구매력과 실물 접근은 다르다 | 공개 성과 읽기에 화폐·기여 조건 없음 | 공개 코드만으로 실물 보급을 보장하지 않음 |
| 이탈권이 약하면 실질적 자유도 약해질 수 있다 | 로컬 권한 통제, 즉시 중단, 독립 노드·포크 | P2P가 모든 권력 문제를 해결하지 않음 |
| 연산 인프라 집중은 접근 비용과 의존을 만들 수 있다 | 공급자 중립 어댑터, 자발적 인프라 운영 | 현재 개인 GPU로 프런티어 모델 학습을 대체한다는 뜻 아님 |
| 자동화와 신규 노동의 관계는 조건에 따라 달라진다 | 일자리 수 대신 인간의 절약된 시간과 접근성 연구 | AGI 도래와 완전 자동화는 미입증 |
| 비시장·다중심 제도도 연구할 수 있다 | 토큰 없는 작업 조정, 공개 증거, 독립 정책 | 전 지구 탈화폐 실현 가능성은 별도 연구 필요 |

기술 스택의 최신 릴리스·벤치마크·라이선스는 이 개정에서 전면 재감사하지 않았다. 기존 기술 결정과 실제 검증 전 상태를 유지한다. 구현 시 각 의존성의 버전·라이선스·보안 상태를 고정하고 시험한다.

## v0.6 추가: 범용 집단 지능 연구

2026-12-04 공개 자료 재검색. 기술 논문과 프로젝트 설명을 확인했으며 실행 재현 및 소스 전체 감사는 하지 않았다. [ASI.md](ASI.md)의 연구 가설·비교 실험·한계가 새 기술 방향의 기준이다.

| 자료 | 관측/주장 | 적용 판단 |
|---|---|---|
| [Agensh (Microsoft Research, 2026-10-27)](https://www.microsoft.com/en-us/research/articles/agensh-scaling-organizational-intelligence-to-1024-agents/) | 분산 자기조직 협업을 1,024 에이전트 규모로 연구 | 협업 비교 대상으로 참고; 인터넷 자원봉사 네트워크나 ASI 입증은 아님 |
| [Towards a Science of Scaling Agent Systems](https://arxiv.org/abs/2512.08296) / [Google Research](https://research.google/blog/towards-a-science-of-scaling-agent-systems-when-and-why-agent-systems-work/) | 180개 구성에서 과업별 협업 득실이 다름 | 에이전트 수 증가를 지능 증가와 동일시하지 않음 |
| [Capable language models can outgrow the benefits of collaboration](https://www.nature.com/articles/s42256-026-01268-y) | 강한 모델에서 협업의 한계효용 감소 가능 | 단일 모델 대조군 필수 |
| [Scaling Discovery through Test-Time Communication (2026-09-17)](https://arxiv.org/abs/2609.21032) | 공유 작업공간을 통한 협업·발견 연구 (프리프린트) | 통신의 효과 자체를 독립적으로 측정 |
| [Scaling Inference-Time Compute with Teams of Coding Agents (2026-10-12)](https://arxiv.org/abs/2610.17471) | 병렬 코딩 에이전트의 추론 자원 확장 연구 (프리프린트) | 제한된 공개 소프트웨어 평가의 비교군 |
| [METR 2026-11-20](https://metr.org/blog/2026-11-20-q4-2026-capability-update/) | 평가한 장기 과업의 시간 지평 약 3.6개월마다 두 배 증가 추정 | 추세는 동기이며 RSI 또는 ASI 시점의 증명 아님 |
| [Levels of AGI](https://proceedings.mlr.press/v235/morris24b.html) | 성능 깊이와 일반성, 자율성 구분 | 능력 프로파일의 개념적 기준 |
| [ARC-AGI-3](https://arcprize.org/arc-agi/3) / [Epoch 독립 검토](https://epoch.ai/benchmarks/arc-agi-3/review) | 낯선 환경 적응 평가, 평가 조건의 한계 | 단일 지표 의존 금지; 공개 평가 이용조건 확인 |
| [DiLoCo](https://deepmind.google/research/publications/57039/) / [OpenDiLoCo](https://www.primeintellect.ai/blog/opendiloco) | 저통신 분산 학습 연구 | 추론 네트워크와 별개; MVP의 학습 기능으로 채택하지 않음 |
| [autoresearch](https://github.com/karpathy/autoresearch) | 고정 평가·제한된 실험 예산 | 방법론 참고; 자체 배포나 무제한 루프 미채택 |

현재 권고: 이미 있는 모델의 기능을 활용하는 분산 평가·협업 기반부터 구축한다. 각 논문의 최신 성능을 우리 시스템의 성과로 귀속하지 않으며, 동일한 예산과 과업에서 비교 전에는 SOTA 성능을 주장하지 않는다.
