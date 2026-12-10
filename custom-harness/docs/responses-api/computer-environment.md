# Responses API의 컴퓨터 실행 환경

## 요약

- 글은 Responses API가 모델의 Shell 요청을 받아 호스팅 컨테이너에서 실행하고 결과를 다시 모델에 전달하는 구조를 설명한다.
- 컨테이너에는 입력 파일, 중간 산출물, SQLite 같은 상태를 둘 수 있다. 하네스는 모델이 필요한 일부만 읽도록 파일이나 데이터 위치를 전달할 수 있다.
- 호스팅 사례에서 네트워크는 송신 프록시가 허용 대상을 통제하고, 자격 증명은 승인된 목적지로 나가는 요청에 적용한다. 대화가 길어지면 모델에 전달할 컨텍스트를 압축한다.

## 자체 하네스에서 확인할 점

모델이 보는 명령과 결과, 실행기의 파일 상태, 사용자에게 전달할 산출물의 위치를 각각 추적한다. 같은 작업에서 전체 파일 내용을 매번 입력하는 방식과 실행 환경에서 필요한 부분만 읽는 방식을 비교할 수 있다.

[원문 · From model to agent: Equipping the Responses API with a computer environment](https://openai.com/index/equip-responses-api-computer-environment/)
