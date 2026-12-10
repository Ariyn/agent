# Hugging Face Transformers

## 요약

- Transformers는 모델 정의와 추론 API를 제공한다. 채팅 모델은 역할과 메시지를 모델별 제어 토큰이 들어간 입력으로 바꾸는 채팅 템플릿을 사용한다. [Chat templates](https://huggingface.co/docs/transformers/main/en/chat_templating)
- 도구 사용을 지원하는 템플릿은 도구 정의, 어시스턴트의 도구 호출, 도구 결과를 직렬화한다. `apply_chat_template`로 선택한 모델에서 실제 입력 형식을 확인할 수 있다. [Tool use](https://huggingface.co/docs/transformers/main/en/chat_extras)

## 자체 하네스에서 확인할 점

자체 모델 서빙에서 도구 호출이 누락되면, 도구 스키마가 템플릿을 거쳐 제대로 표현됐는지와 모델이 생성한 문자열이 구조화 항목으로 제대로 파싱됐는지를 각각 확인한다.

[원문 · Hugging Face Transformers](https://github.com/huggingface/transformers)
